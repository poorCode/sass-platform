// Package catalog holds the gateway's in-process model catalog snapshot
// (docs/architecture/data-plane-gateway.md §7, ADR-0012,
// docs/data/model-catalog.md §4-§5).
//
// It loads the full `models` table from PostgreSQL into an atomic value and
// exposes the lookups the /v1 pipeline needs: Resolve(modelName) for request
// validation and /v1/models list/get pagination. Only status IN
// ('active','deprecated') models are callable and listed; `disabled` and
// `retired` models resolve to model_not_found.
//
// The snapshot is loaded at startup and refreshed at runtime by a 30s
// periodic full reload or immediately when the Redis catalog:version key
// changes (checked every 1s; ADR-0012, T-GW-12). A failed refresh keeps the
// last good snapshot; before any successful load lookups and quotas fail with
// 503 service_unavailable. The snapshot carries the full models table, the
// per-project quotas and the default quota, swapped atomically as one value.
package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
	"github.com/zeromicro/go-zero/core/logc"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// Status values (docs/data/model-catalog.md §5).
const (
	StatusActive     = "active"
	StatusDeprecated = "deprecated"
	StatusDisabled   = "disabled"
	StatusRetired    = "retired"
)

// Price is the model price version effective at the time the snapshot was
// loaded (half-open interval [effective_from, effective_to), per 1M tokens in
// integer micro-units; docs/data/model-catalog.md §2). Nil on a Model when no
// price version is active.
type Price struct {
	InputPrice     int64
	OutputPrice    int64
	CacheReadPrice *int64
	EffectiveFrom  time.Time
	EffectiveTo    *time.Time
}

// Model is one catalog entry as the gateway needs it.
type Model struct {
	ID                string
	ModelName         string
	Provider          string
	RouterModelID     string
	Modalities        []string
	ContextWindow     int
	MaxOutputTokens   int
	Status            string
	DeprecatedAt      *time.Time
	PTMultiplierMicro int64
	CreatedAt         time.Time
	// Price is the price version effective at snapshot load time; nil when
	// no price version covers that instant. Used by the personal quota
	// reservation/discount path (PQ-06).
	Price *Price
}

// Callable reports whether the model may be called and listed
// (active or deprecated).
func (m Model) Callable() bool {
	return m.Status == StatusActive || m.Status == StatusDeprecated
}

// ListItem is one page entry from List.
type ListItem struct {
	Model Model
}

// ErrNoSnapshot is returned by lookups before the first successful load.
var ErrNoSnapshot = errors.New("catalog: snapshot not loaded")

// Snapshot is the immutable view of the catalog, quotas and default quota. It
// is replaced wholesale by Refresh (atomic.Value whole-snapshot swap).
type Snapshot struct {
	byName   map[string]Model
	byID     map[string]Model
	ordered  []Model // callable models sorted by ModelName ascending
	quotas   map[string]ratelimit.Quota
	defaultQ ratelimit.Quota
}

// Config configures the snapshot refresh loop and the default quota carried in
// the snapshot (ADR-0012).
type Config struct {
	// RefreshInterval is the periodic full reload interval (default 30s).
	RefreshInterval time.Duration
	// VersionPollInterval is how often catalog:version is compared (default 1s).
	VersionPollInterval time.Duration
	// DefaultQuota is the platform default quota for projects without a
	// quotas row (zero fields inherit ratelimit.DefaultQuota()).
	DefaultQuota ratelimit.Quota
	// Clock is the time source used to select the current price version at
	// refresh time (ADR-0012, testing-strategy §2.3: injectable clock). Nil
	// uses clock.System.
	Clock clock.Clock
}

func normalizeConfig(c Config) Config {
	if c.RefreshInterval <= 0 {
		c.RefreshInterval = 30 * time.Second
	}
	if c.VersionPollInterval <= 0 {
		c.VersionPollInterval = time.Second
	}
	def := ratelimit.DefaultQuota()
	if c.DefaultQuota.RPM <= 0 {
		c.DefaultQuota.RPM = def.RPM
	}
	if c.DefaultQuota.TPM <= 0 {
		c.DefaultQuota.TPM = def.TPM
	}
	if c.DefaultQuota.Concurrency <= 0 {
		c.DefaultQuota.Concurrency = def.Concurrency
	}
	if c.DefaultQuota.MonthlyTokenQuota <= 0 {
		c.DefaultQuota.MonthlyTokenQuota = def.MonthlyTokenQuota
	}
	return c
}

// Snapshotter holds the current Snapshot and reloads it from PG (periodic
// full reload + catalog:version watch).
type Snapshotter struct {
	db  *sql.DB
	rds *redis.Redis
	cfg Config
	clk clock.Clock
	cur atomic.Pointer[Snapshot]

	// version is the last catalog:version value observed (guarded by mu).
	mu      sync.Mutex
	version string
	hasVer  bool

	startOnce sync.Once
	stopOnce  sync.Once
	stopCh    chan struct{}
	wg        sync.WaitGroup
}

// NewSnapshotter returns an empty Snapshotter (no Redis version watch, default
// intervals); call Refresh or Start to load it.
func NewSnapshotter(db *sql.DB) *Snapshotter {
	return NewSnapshotterWithConfig(db, nil, Config{})
}

// NewSnapshotterWithConfig returns a Snapshotter with the given refresh
// configuration and optional Redis client for catalog:version watching.
func NewSnapshotterWithConfig(db *sql.DB, rds *redis.Redis, cfg Config) *Snapshotter {
	clk := cfg.Clock
	if clk == nil {
		clk = clock.System{}
	}
	return &Snapshotter{db: db, rds: rds, cfg: normalizeConfig(cfg), clk: clk, stopCh: make(chan struct{})}
}

// Bootstrap performs the startup preload (ADR-0012): it reads the current
// catalog:version, then loads the full snapshot. On failure the error is
// returned and no snapshot is available (lookups → 503).
func (s *Snapshotter) Bootstrap(ctx context.Context) error {
	s.readAndRememberVersion(ctx)
	return s.Refresh(ctx)
}

// Start launches the background refresh loop: a periodic full reload and, when
// Redis is configured, a catalog:version comparison every VersionPollInterval.
// It is safe to call once; Stop ends the loop.
func (s *Snapshotter) Start() {
	s.startOnce.Do(func() {
		s.wg.Add(1)
		go s.loop()
	})
}

// Stop terminates the background refresh loop and waits for it to exit.
func (s *Snapshotter) Stop() {
	s.stopOnce.Do(func() { close(s.stopCh) })
	s.wg.Wait()
}

func (s *Snapshotter) loop() {
	defer s.wg.Done()
	refreshT := time.NewTicker(s.cfg.RefreshInterval)
	defer refreshT.Stop()
	var versionT *time.Ticker
	var versionC <-chan time.Time
	if s.rds != nil {
		versionT = time.NewTicker(s.cfg.VersionPollInterval)
		defer versionT.Stop()
		versionC = versionT.C
	}
	for {
		select {
		case <-s.stopCh:
			return
		case <-refreshT.C:
			s.refreshWithTimeout("periodic catalog refresh failed")
		case <-versionC:
			if s.versionChanged() {
				s.refreshWithTimeout("catalog version change refresh failed")
			}
		}
	}
}

func (s *Snapshotter) refreshWithTimeout(errMsg string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := s.Refresh(ctx); err != nil {
		logc.Errorw(ctx, "gateway: "+errMsg, logc.Field("error", err))
	}
}

// readVersion reads catalog:version from Redis ("" when absent/unavailable).
func (s *Snapshotter) readVersion(ctx context.Context) (string, bool) {
	if s.rds == nil {
		return "", false
	}
	v, err := s.rds.GetCtx(ctx, ratelimit.CatalogVersionKey)
	if err != nil {
		logc.Errorw(ctx, "gateway: read catalog version failed", logc.Field("error", err))
		return "", false
	}
	return v, true
}

// readAndRememberVersion records the current version at startup so the first
// poll does not trigger a redundant refresh.
func (s *Snapshotter) readAndRememberVersion(ctx context.Context) {
	if s.rds == nil {
		return
	}
	if v, ok := s.readVersion(ctx); ok {
		s.mu.Lock()
		s.version, s.hasVer = v, true
		s.mu.Unlock()
	}
}

// versionChanged reports whether catalog:version differs from the last
// observed value and records the new value. A Redis read failure is not a
// change (the periodic refresh remains the fallback).
func (s *Snapshotter) versionChanged() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	v, ok := s.readVersion(ctx)
	if !ok {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hasVer && s.version == v {
		return false
	}
	s.version, s.hasVer = v, true
	return true
}

// Refresh reloads the full models table, per-project quotas and default quota
// into a new Snapshot and swaps it in atomically. On error the previous
// snapshot is kept (callers log; no-cache remains ErrNoSnapshot → 503
// service_unavailable).
func (s *Snapshotter) Refresh(ctx context.Context) error {
	if s.db == nil {
		return errors.New("catalog: nil database")
	}
	models, err := s.loadModels(ctx)
	if err != nil {
		return err
	}
	quotas, err := s.loadQuotas(ctx)
	if err != nil {
		return err
	}
	s.cur.Store(newSnapshot(models, quotas, s.cfg.DefaultQuota))
	return nil
}

func (s *Snapshotter) loadModels(ctx context.Context) ([]Model, error) {
	// The current price version (effective_from <= now < effective_to) is
	// joined in the same query; price intervals never overlap, so at most one
	// row matches per model. The snapshotter clock is injected (ADR-0012,
	// testing-strategy §2.3) so tests can pin the price boundary.
	now := s.clk.Now().UTC()
	rows, err := s.db.QueryContext(ctx, `
		SELECT m.id, m.model_name, m.provider, m.router_model_id, to_json(m.modalities)::text,
		       m.context_window, m.max_output_tokens, m.status, m.deprecated_at,
		       m.pt_multiplier_micro, m.created_at,
		       p.input_price, p.output_price, p.cache_read_price, p.effective_from, p.effective_to
		FROM models m
		LEFT JOIN model_prices p ON p.model_id = m.id
		  AND p.effective_from <= $1 AND (p.effective_to IS NULL OR p.effective_to > $1)`, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var models []Model
	for rows.Next() {
		var (
			m         Model
			modality  string
			dep       sql.NullTime
			inPrice   sql.NullInt64
			outPrice  sql.NullInt64
			cacheRead sql.NullInt64
			effFrom   sql.NullTime
			effTo     sql.NullTime
		)
		if err := rows.Scan(&m.ID, &m.ModelName, &m.Provider, &m.RouterModelID, &modality,
			&m.ContextWindow, &m.MaxOutputTokens, &m.Status, &dep,
			&m.PTMultiplierMicro, &m.CreatedAt,
			&inPrice, &outPrice, &cacheRead, &effFrom, &effTo); err != nil {
			return nil, err
		}
		if modality != "" {
			if err := json.Unmarshal([]byte(modality), &m.Modalities); err != nil {
				return nil, err
			}
		}
		if dep.Valid {
			t := dep.Time.UTC()
			m.DeprecatedAt = &t
		}
		m.CreatedAt = m.CreatedAt.UTC()
		if inPrice.Valid && outPrice.Valid && effFrom.Valid {
			p := &Price{
				InputPrice:    inPrice.Int64,
				OutputPrice:   outPrice.Int64,
				EffectiveFrom: effFrom.Time.UTC(),
			}
			if cacheRead.Valid {
				v := cacheRead.Int64
				p.CacheReadPrice = &v
			}
			if effTo.Valid {
				t := effTo.Time.UTC()
				p.EffectiveTo = &t
			}
			m.Price = p
		}
		models = append(models, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return models, nil
}

func (s *Snapshotter) loadQuotas(ctx context.Context) (map[string]ratelimit.Quota, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT project_id, rpm, tpm, concurrency, monthly_token_quota FROM quotas`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	quotas := map[string]ratelimit.Quota{}
	for rows.Next() {
		var (
			pid string
			q   ratelimit.Quota
		)
		if err := rows.Scan(&pid, &q.RPM, &q.TPM, &q.Concurrency, &q.MonthlyTokenQuota); err != nil {
			return nil, err
		}
		quotas[pid] = q
	}
	return quotas, rows.Err()
}

// newSnapshot builds the indexed snapshot from models, quotas and the default
// quota.
func newSnapshot(models []Model, quotas map[string]ratelimit.Quota, defaultQ ratelimit.Quota) *Snapshot {
	s := &Snapshot{
		byName:   make(map[string]Model, len(models)),
		byID:     make(map[string]Model, len(models)),
		quotas:   quotas,
		defaultQ: defaultQ,
	}
	if s.quotas == nil {
		s.quotas = map[string]ratelimit.Quota{}
	}
	for _, m := range models {
		s.byName[m.ModelName] = m
		s.byID[m.ID] = m
		if m.Callable() {
			s.ordered = append(s.ordered, m)
		}
	}
	sort.Slice(s.ordered, func(i, j int) bool { return s.ordered[i].ModelName < s.ordered[j].ModelName })
	return s
}

// Quota implements ratelimit.QuotaSource from the in-process snapshot: a
// project's quotas row when present, otherwise the snapshot default quota. It
// returns ErrNoSnapshot before the first successful load (callers map it to
// 503 service_unavailable, data-plane-gateway §11).
func (s *Snapshotter) Quota(_ context.Context, projectID string) (ratelimit.Quota, error) {
	snap, err := s.Current()
	if err != nil {
		return ratelimit.Quota{}, err
	}
	if q, ok := snap.quotas[projectID]; ok {
		return normalizeQuota(q, snap.defaultQ), nil
	}
	return snap.defaultQ, nil
}

// normalizeQuota fills non-positive RPM/TPM/concurrency from the default
// quota so malformed snapshot entries never disable a dimension. The monthly
// token quota is only replaced when negative: PostgreSQL allows
// monthly_token_quota = 0 (CHECK >= 0) as a deliberate "no monthly tokens"
// hard stop, so zero must be preserved and reject with quota_exceeded.
func normalizeQuota(q, def ratelimit.Quota) ratelimit.Quota {
	if q.RPM <= 0 {
		q.RPM = def.RPM
	}
	if q.TPM <= 0 {
		q.TPM = def.TPM
	}
	if q.Concurrency <= 0 {
		q.Concurrency = def.Concurrency
	}
	if q.MonthlyTokenQuota < 0 {
		q.MonthlyTokenQuota = def.MonthlyTokenQuota
	}
	return q
}

// Loaded reports whether a snapshot has been loaded.
func (s *Snapshotter) Loaded() bool { return s.cur.Load() != nil }

// Current returns the active snapshot or ErrNoSnapshot.
func (s *Snapshotter) Current() (*Snapshot, error) {
	snap := s.cur.Load()
	if snap == nil {
		return nil, ErrNoSnapshot
	}
	return snap, nil
}

// Resolve returns the callable (active/deprecated) model for an external
// model name. It returns a 404 model_not_found platform error when the name is
// unknown, disabled or retired, and 503 service_unavailable when no snapshot
// has ever been loaded.
func (s *Snapshotter) Resolve(name string) (Model, *apperror.Error) {
	snap, err := s.Current()
	if err != nil {
		return Model{}, apperror.NewV1("service_unavailable", "")
	}
	m, ok := snap.byName[name]
	if !ok || !m.Callable() {
		return Model{}, apperror.NewV1("model_not_found", "")
	}
	return m, nil
}

// ListParams selects one page of callable models for GET /v1/models.
type ListParams struct {
	// Limit is the page size (1..10000; callers apply the default/max).
	Limit int
	// Desc orders by model_name descending (default true).
	Desc bool
	// After is the exclusive cursor: the model_name (id) of the last item on
	// the previous page.
	After string
}

// ListPage is the result of List.
type ListPage struct {
	Items   []Model
	HasMore bool
}

// List returns one page of callable models ordered by model_name (ascending
// or descending) after the exclusive cursor After (v1-contract §2.3). Idle
// cursor names not present in the list are treated as a position in the
// ordering (they simply never match; the page starts after them).
func (s *Snapshotter) List(p ListParams) (ListPage, *apperror.Error) {
	snap, err := s.Current()
	if err != nil {
		return ListPage{}, apperror.NewV1("service_unavailable", "")
	}
	items := snap.ordered
	if p.Desc {
		items = reversed(items)
	}
	limit := p.Limit
	if limit <= 0 {
		limit = 10000
	}
	start := 0
	if p.After != "" {
		// Skip through the cursor item; if the cursor is not in the list,
		// find the position where it would sort and start there (OpenAI's
		// "after" is the last item id of the previous page).
		start = sort.Search(len(items), func(i int) bool {
			if p.Desc {
				return items[i].ModelName < p.After
			}
			return items[i].ModelName > p.After
		})
		if start < len(items) && items[start].ModelName == p.After {
			start++
		}
	}
	if start > len(items) {
		start = len(items)
	}
	rest := items[start:]
	page := ListPage{Items: rest}
	if len(rest) > limit {
		page.Items = rest[:limit]
		page.HasMore = true
	}
	if page.Items == nil {
		page.Items = []Model{}
	}
	return page, nil
}

// Get returns one callable model by external model name (id), or a 404
// model_not_found error.
func (s *Snapshotter) Get(name string) (Model, *apperror.Error) {
	return s.Resolve(name)
}

// ModelByID returns the model with the internal catalog id, regardless of
// status (used for metering/usage events).
func (s *Snapshotter) ModelByID(id string) (Model, bool) {
	snap := s.cur.Load()
	if snap == nil {
		return Model{}, false
	}
	m, ok := snap.byID[id]
	return m, ok
}

// reversed returns a reversed copy of items.
func reversed(items []Model) []Model {
	out := make([]Model, len(items))
	for i, m := range items {
		out[len(items)-1-i] = m
	}
	return out
}
