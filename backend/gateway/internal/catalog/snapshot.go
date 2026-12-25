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
// IMP-10 loads the snapshot at startup. IMP-11 adds the runtime refresh
// (30s poll + catalog:version watch); Refresh and the atomic swap are already
// safe to call concurrently.
package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"sync/atomic"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/apperror"
)

// Status values (docs/data/model-catalog.md §5).
const (
	StatusActive     = "active"
	StatusDeprecated = "deprecated"
	StatusDisabled   = "disabled"
	StatusRetired    = "retired"
)

// Model is one catalog entry as the gateway needs it.
type Model struct {
	ID              string
	ModelName       string
	Provider        string
	RouterModelID   string
	Modalities      []string
	ContextWindow   int
	MaxOutputTokens int
	Status          string
	DeprecatedAt    *time.Time
	CreatedAt       time.Time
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

// Snapshot is the immutable view of the catalog. It is replaced wholesale by
// Refresh.
type Snapshot struct {
	byName  map[string]Model
	byID    map[string]Model
	ordered []Model // callable models sorted by ModelName ascending
}

// Snapshotter holds the current catalog Snapshot and reloads it from PG.
type Snapshotter struct {
	db  *sql.DB
	cur atomic.Pointer[Snapshot]
}

// NewSnapshotter returns an empty Snapshotter; call Refresh to load it.
func NewSnapshotter(db *sql.DB) *Snapshotter { return &Snapshotter{db: db} }

// Refresh reloads the full models table into a new Snapshot and swaps it in.
// On error the previous snapshot is kept (callers log; no-cache remains
// ErrNoSnapshot → 503 service_unavailable).
func (s *Snapshotter) Refresh(ctx context.Context) error {
	if s.db == nil {
		return errors.New("catalog: nil database")
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, model_name, provider, router_model_id, to_json(modalities)::text,
		       context_window, max_output_tokens, status, deprecated_at, created_at
		FROM models`)
	if err != nil {
		return err
	}
	defer rows.Close()

	var models []Model
	for rows.Next() {
		var (
			m        Model
			modality string
			dep      sql.NullTime
		)
		if err := rows.Scan(&m.ID, &m.ModelName, &m.Provider, &m.RouterModelID, &modality,
			&m.ContextWindow, &m.MaxOutputTokens, &m.Status, &dep, &m.CreatedAt); err != nil {
			return err
		}
		if modality != "" {
			if err := json.Unmarshal([]byte(modality), &m.Modalities); err != nil {
				return err
			}
		}
		if dep.Valid {
			t := dep.Time.UTC()
			m.DeprecatedAt = &t
		}
		m.CreatedAt = m.CreatedAt.UTC()
		models = append(models, m)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	s.cur.Store(newSnapshot(models))
	return nil
}

// newSnapshot builds the indexed snapshot from models.
func newSnapshot(models []Model) *Snapshot {
	s := &Snapshot{
		byName: make(map[string]Model, len(models)),
		byID:   make(map[string]Model, len(models)),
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
