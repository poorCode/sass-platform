package ops

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/audit"
	"github.com/poorCode/sass-platform/backend/internal/catalog"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/pagination"
	"github.com/poorCode/sass-platform/backend/internal/ptcalc"
	"github.com/poorCode/sass-platform/backend/internal/sqllike"
)

// Model is the ops view of a catalog model (docs/data/model-catalog.md §1).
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
	// PTMultiplierMicro is the pt 倍率 in integer micro-units (1_000_000 =
	// 1.000000 list price; 0 = 不扣预算模型, docs/data/model-catalog.md §1).
	PTMultiplierMicro int64
	Version           int64
	CreatedAt         time.Time
	UpdatedAt         time.Time
	// CurrentPrice is the price version covering now (list/details); nil when
	// no price version is active at the current time.
	CurrentPrice *Price
	// Prices is populated on GET /models/:id (all versions, ascending).
	Prices []Price
}

// Price is one immutable price version (docs/data/model-catalog.md §2).
type Price struct {
	ID              string
	InputPrice      int64
	OutputPrice     int64
	CacheReadPrice  *int64
	CacheWritePrice *int64
	ReasoningPrice  *int64
	EffectiveFrom   time.Time
	EffectiveTo     *time.Time
}

// ModelPage is a cursor page of models.
type ModelPage struct {
	Items      []Model
	NextCursor *string
}

// PricePage is a cursor page of price versions.
type PricePage struct {
	Items      []Price
	NextCursor *string
}

// ListModelsInput filters GET /ops/api/models.
type ListModelsInput struct {
	Status string
	Q      string
	Limit  int
	Cursor string
}

// CreateModelInput is POST /ops/api/models. Status is always "active".
type CreateModelInput struct {
	ModelName       string
	Provider        string
	RouterModelID   string
	Modalities      []string
	ContextWindow   int
	MaxOutputTokens int
	// PTMultiplierMicro defaults to ptcalc.DefaultMultiplierMicro (1_000_000)
	// when nil.
	PTMultiplierMicro *int64
}

// PatchModelInput is PATCH /ops/api/models/:id. Nil/empty fields are unchanged;
// ModelName presence is rejected (immutable).
type PatchModelInput struct {
	ID              string
	Provider        string
	RouterModelID   string
	Modalities      []string
	ContextWindow   *int
	MaxOutputTokens *int
	Version         int64
	ModelName       *string
	// PTMultiplierMicro is the optional new pt 倍率 (non-negative micro-units).
	PTMultiplierMicro *int64
}

// SetStatusInput is POST /ops/api/models/:id/status.
type SetStatusInput struct {
	ID      string
	Status  string
	Version int64
}

// ListPricesInput is GET /ops/api/models/:id/prices.
type ListPricesInput struct {
	ModelID string
	Limit   int
	Cursor  string
}

// AddPriceInput is POST /ops/api/models/:id/prices.
type AddPriceInput struct {
	ModelID         string
	InputPrice      int64
	OutputPrice     int64
	CacheReadPrice  *int64
	CacheWritePrice *int64
	ReasoningPrice  *int64
	EffectiveFrom   string
}

const modelColumns = `id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens,
	status, deprecated_at, pt_multiplier_micro, version, created_at, updated_at`

func scanModel(scan func(...any) error) (*Model, error) {
	var m Model
	var modalities string
	if err := scan(&m.ID, &m.ModelName, &m.Provider, &m.RouterModelID, &modalities,
		&m.ContextWindow, &m.MaxOutputTokens, &m.Status, &m.DeprecatedAt, &m.PTMultiplierMicro, &m.Version,
		&m.CreatedAt, &m.UpdatedAt); err != nil {
		return nil, err
	}
	m.Modalities = decodeModalities(modalities)
	return &m, nil
}

// decodeModalities parses the PostgreSQL text[] literal ({a,b,"c,d"}) into a
// []string. The pgx stdlib driver returns arrays as text; a literal is built
// from quoted elements so commas inside an element are preserved.
func decodeModalities(lit string) []string {
	s := strings.TrimSpace(lit)
	if strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}") {
		s = s[1 : len(s)-1]
	}
	if s == "" {
		return []string{}
	}
	var out []string
	var cur strings.Builder
	inQuote := false
	escaped := false
	for _, r := range s {
		switch {
		case escaped:
			cur.WriteRune(r)
			escaped = false
		case r == '\\' && inQuote:
			escaped = true
		case r == '"':
			inQuote = !inQuote
		case r == ',' && !inQuote:
			out = append(out, cur.String())
			cur.Reset()
		default:
			cur.WriteRune(r)
		}
	}
	out = append(out, cur.String())
	return out
}

func validateModalities(mods []string) error {
	if len(mods) == 0 {
		return apperror.ValidationFailed("modalities", "modalities must not be empty")
	}
	for _, m := range mods {
		if strings.TrimSpace(m) == "" {
			return apperror.ValidationFailed("modalities", "modalities must not contain empty values")
		}
	}
	return nil
}

func modelAuditFields(m *Model) map[string]any {
	return map[string]any{
		"model_name":          m.ModelName,
		"provider":            m.Provider,
		"router_model_id":     m.RouterModelID,
		"modalities":          m.Modalities,
		"context_window":      m.ContextWindow,
		"max_output_tokens":   m.MaxOutputTokens,
		"status":              m.Status,
		"deprecated_at":       formatTimePtr(m.DeprecatedAt),
		"pt_multiplier_micro": m.PTMultiplierMicro,
	}
}

func priceAuditFields(p *Price) map[string]any {
	fields := map[string]any{
		"effective_from": formatTime(p.EffectiveFrom),
		"input_price":    p.InputPrice,
		"output_price":   p.OutputPrice,
	}
	if p.EffectiveTo != nil {
		fields["effective_to"] = formatTime(*p.EffectiveTo)
	}
	if p.CacheReadPrice != nil {
		fields["cache_read_price"] = *p.CacheReadPrice
	}
	if p.CacheWritePrice != nil {
		fields["cache_write_price"] = *p.CacheWritePrice
	}
	if p.ReasoningPrice != nil {
		fields["reasoning_price"] = *p.ReasoningPrice
	}
	return fields
}

// ---------------------------------------------------------------------------
// ListModels — GET /ops/api/models
// ---------------------------------------------------------------------------

// ListModels lists models of every status (ops-console §4.2): optional status
// filter, q substring match on model_name, cursor pagination ordered by
// created_at DESC, id DESC, each item carrying its currently effective price.
func (s *Service) ListModels(ctx context.Context, in ListModelsInput) (*ModelPage, error) {
	limit, err := pageLimit(in.Limit)
	if err != nil {
		return nil, err
	}
	if in.Status != "" && !catalog.ValidStatus(in.Status) {
		return nil, apperror.ValidationFailed("status", "status must be one of active, disabled, deprecated, retired")
	}

	args := []any{}
	where := []string{"TRUE"}
	n := 1
	if in.Status != "" {
		where = append(where, fmt.Sprintf("status = $%d", n))
		args = append(args, in.Status)
		n++
	}
	if q := strings.TrimSpace(in.Q); q != "" {
		where = append(where, fmt.Sprintf("model_name ILIKE $%d", n))
		args = append(args, sqllike.Contains(q))
		n++
	}
	cursorTS, cursorID, hasCursor, err := decodeIDCursor(in.Cursor)
	if err != nil {
		return nil, err
	}
	if hasCursor {
		where = append(where, fmt.Sprintf("(created_at, id) < ($%d, $%d)", n, n+1))
		args = append(args, cursorTS, cursorID)
		n += 2
	}
	query := fmt.Sprintf(`SELECT %s FROM models WHERE %s ORDER BY created_at DESC, id DESC LIMIT $%d`,
		modelColumns, strings.Join(where, " AND "), n)
	args = append(args, limit+1)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("ops list models: %w", err)
	}
	defer rows.Close()
	var models []Model
	for rows.Next() {
		m, err := scanModel(rows.Scan)
		if err != nil {
			return nil, fmt.Errorf("ops list models: scan: %w", err)
		}
		models = append(models, *m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Current effective price (effective_from <= now < effective_to) per model.
	now := s.clk.Now()
	for i := range models {
		p, err := s.currentPrice(ctx, models[i].ID, now)
		if err != nil {
			return nil, err
		}
		models[i].CurrentPrice = p
	}

	page, next := pagination.PageFrom(models, limit, func(m Model) string { return cursorKey(m.CreatedAt, m.ID) })
	return &ModelPage{Items: page.Items, NextCursor: next}, nil
}

func (s *Service) currentPrice(ctx context.Context, modelID string, now time.Time) (*Price, error) {
	p, err := scanPrice(s.db.QueryRowContext(ctx, `
		SELECT id, input_price, output_price, cache_read_price, cache_write_price, reasoning_price, effective_from, effective_to
		FROM model_prices
		WHERE model_id = $1 AND effective_from <= $2 AND (effective_to IS NULL OR effective_to > $2)
		ORDER BY effective_from DESC LIMIT 1`, modelID, now).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("ops current price: %w", err)
	}
	return p, nil
}

const priceColumns = `id, input_price, output_price, cache_read_price, cache_write_price, reasoning_price, effective_from, effective_to`

func scanPrice(scan func(...any) error) (*Price, error) {
	var p Price
	if err := scan(&p.ID, &p.InputPrice, &p.OutputPrice, &p.CacheReadPrice, &p.CacheWritePrice,
		&p.ReasoningPrice, &p.EffectiveFrom, &p.EffectiveTo); err != nil {
		return nil, err
	}
	return &p, nil
}

func (s *Service) priceRows(ctx context.Context, q queryer, modelID string) ([]Price, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+priceColumns+` FROM model_prices WHERE model_id = $1 ORDER BY effective_from ASC, id ASC`, modelID)
	if err != nil {
		return nil, fmt.Errorf("ops load prices: %w", err)
	}
	defer rows.Close()
	var out []Price
	for rows.Next() {
		p, err := scanPrice(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// ---------------------------------------------------------------------------
// GetModel — GET /ops/api/models/:id
// ---------------------------------------------------------------------------

// GetModel returns one model with all price versions ascending.
func (s *Service) GetModel(ctx context.Context, id string) (*Model, error) {
	m, err := s.loadModel(ctx, s.db, id)
	if err != nil {
		return nil, err
	}
	prices, err := s.priceRows(ctx, s.db, id)
	if err != nil {
		return nil, err
	}
	m.Prices = prices
	now := s.clk.Now()
	cur, err := s.currentPrice(ctx, id, now)
	if err != nil {
		return nil, err
	}
	m.CurrentPrice = cur
	return m, nil
}

func (s *Service) loadModel(ctx context.Context, q queryer, id string) (*Model, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+modelColumns+` FROM models WHERE id = $1`, id)
	if err != nil {
		return nil, fmt.Errorf("ops get model: %w", err)
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, apperror.NotFound()
	}
	m, err := scanModel(rows.Scan)
	if err != nil {
		return nil, fmt.Errorf("ops get model: scan: %w", err)
	}
	return m, rows.Err()
}

// ---------------------------------------------------------------------------
// CreateModel — POST /ops/api/models
// ---------------------------------------------------------------------------

// CreateModel creates a model with status fixed to active, writes model.created
// to ops_audit_events in the same transaction and bumps catalog:version after
// commit. A duplicate model_name is 409 conflict.
func (s *Service) CreateModel(ctx context.Context, actor Actor, in CreateModelInput) (*Model, error) {
	name := strings.TrimSpace(in.ModelName)
	if name == "" {
		return nil, apperror.ValidationFailed("model_name", "model_name is required")
	}
	if strings.TrimSpace(in.Provider) == "" {
		return nil, apperror.ValidationFailed("provider", "provider is required")
	}
	if strings.TrimSpace(in.RouterModelID) == "" {
		return nil, apperror.ValidationFailed("router_model_id", "router_model_id is required")
	}
	if err := validateModalities(in.Modalities); err != nil {
		return nil, err
	}
	if in.ContextWindow <= 0 {
		return nil, apperror.ValidationFailed("context_window", "context_window must be greater than 0")
	}
	if in.MaxOutputTokens <= 0 {
		return nil, apperror.ValidationFailed("max_output_tokens", "max_output_tokens must be greater than 0")
	}
	multiplier := ptcalc.DefaultMultiplierMicro
	if in.PTMultiplierMicro != nil {
		if *in.PTMultiplierMicro < 0 {
			return nil, apperror.ValidationFailed("pt_multiplier_micro", "pt_multiplier_micro must be greater than or equal to 0")
		}
		multiplier = *in.PTMultiplierMicro
	}

	now := s.clk.Now()
	id := ids.Real("mdl_")
	m := &Model{
		ID:                id,
		ModelName:         name,
		Provider:          strings.TrimSpace(in.Provider),
		RouterModelID:     strings.TrimSpace(in.RouterModelID),
		Modalities:        in.Modalities,
		ContextWindow:     in.ContextWindow,
		MaxOutputTokens:   in.MaxOutputTokens,
		Status:            "active",
		PTMultiplierMicro: multiplier,
		Version:           1,
		CreatedAt:         now,
		UpdatedAt:         now,
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("ops create model: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `INSERT INTO models
		(id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens, status, pt_multiplier_micro, version, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, 'active', $8, 1, $9, $9)`,
		m.ID, m.ModelName, m.Provider, m.RouterModelID, m.Modalities, m.ContextWindow, m.MaxOutputTokens, m.PTMultiplierMicro, now); err != nil {
		if isUniqueViolation(err, "models_model_name_key") || isUniqueViolation(err, "") {
			return nil, apperror.Conflict("A model with this model_name already exists.")
		}
		return nil, fmt.Errorf("ops create model: insert: %w", err)
	}
	if err := s.audit.WriteOpsTx(ctx, tx, audit.Event{
		Actor: actor.opsActor(), Action: "model.created", TargetType: "model", TargetID: m.ID,
		After: modelAuditFields(m), IP: actor.IP, UserAgent: actor.UserAgent, CreatedAt: now,
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("ops create model: commit: %w", err)
	}
	s.bumpCatalogVersion(ctx)
	return m, nil
}

// ---------------------------------------------------------------------------
// PatchModel — PATCH /ops/api/models/:id
// ---------------------------------------------------------------------------

// PatchModel updates a model's editable fields under optimistic locking
// (version). model_name is immutable: its presence in the request is rejected
// with 400 validation_failed (param model_name). A stale version is 409
// conflict; an unknown model is 404 not_found.
func (s *Service) PatchModel(ctx context.Context, actor Actor, in PatchModelInput) (*Model, error) {
	if in.ModelName != nil {
		return nil, apperror.ValidationFailed("model_name", "model_name cannot be changed")
	}
	if in.Modalities != nil {
		if err := validateModalities(in.Modalities); err != nil {
			return nil, err
		}
	}
	if in.ContextWindow != nil && *in.ContextWindow <= 0 {
		return nil, apperror.ValidationFailed("context_window", "context_window must be greater than 0")
	}
	if in.MaxOutputTokens != nil && *in.MaxOutputTokens <= 0 {
		return nil, apperror.ValidationFailed("max_output_tokens", "max_output_tokens must be greater than 0")
	}
	if in.PTMultiplierMicro != nil && *in.PTMultiplierMicro < 0 {
		return nil, apperror.ValidationFailed("pt_multiplier_micro", "pt_multiplier_micro must be greater than or equal to 0")
	}
	if in.Version <= 0 {
		return nil, apperror.ValidationFailed("version", "version is required")
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("ops patch model: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	before, err := s.loadModelForUpdate(ctx, tx, in.ID)
	if err != nil {
		return nil, err
	}
	if before.Version != in.Version {
		return nil, apperror.Conflict("The model has been modified by another request.")
	}

	after := *before
	if strings.TrimSpace(in.Provider) != "" {
		after.Provider = strings.TrimSpace(in.Provider)
	}
	if strings.TrimSpace(in.RouterModelID) != "" {
		after.RouterModelID = strings.TrimSpace(in.RouterModelID)
	}
	if in.Modalities != nil {
		after.Modalities = in.Modalities
	}
	if in.ContextWindow != nil {
		after.ContextWindow = *in.ContextWindow
	}
	if in.MaxOutputTokens != nil {
		after.MaxOutputTokens = *in.MaxOutputTokens
	}
	if in.PTMultiplierMicro != nil {
		after.PTMultiplierMicro = *in.PTMultiplierMicro
	}
	now := s.clk.Now()
	after.Version = before.Version + 1
	after.UpdatedAt = now

	res, err := tx.ExecContext(ctx, `UPDATE models SET provider = $1, router_model_id = $2, modalities = $3,
		context_window = $4, max_output_tokens = $5, pt_multiplier_micro = $6, version = $7, updated_at = $8
		WHERE id = $9 AND version = $10`,
		after.Provider, after.RouterModelID, after.Modalities, after.ContextWindow, after.MaxOutputTokens,
		after.PTMultiplierMicro, after.Version, now, in.ID, in.Version)
	if err != nil {
		return nil, fmt.Errorf("ops patch model: update: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, apperror.Conflict("The model has been modified by another request.")
	}
	if err := s.audit.WriteOpsTx(ctx, tx, audit.Event{
		Actor: actor.opsActor(), Action: "model.updated", TargetType: "model", TargetID: in.ID,
		Before: modelAuditFields(before), After: modelAuditFields(&after),
		IP: actor.IP, UserAgent: actor.UserAgent, CreatedAt: now,
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("ops patch model: commit: %w", err)
	}
	s.bumpCatalogVersion(ctx)
	if prices, err := s.priceRows(ctx, s.db, in.ID); err == nil {
		after.Prices = prices
	}
	if cur, err := s.currentPrice(ctx, in.ID, now); err == nil {
		after.CurrentPrice = cur
	}
	return &after, nil
}

// loadModelForUpdate loads a model row FOR UPDATE inside tx (404 if missing).
func (s *Service) loadModelForUpdate(ctx context.Context, tx *sql.Tx, id string) (*Model, error) {
	rows, err := tx.QueryContext(ctx, `SELECT `+modelColumns+` FROM models WHERE id = $1 FOR UPDATE`, id)
	if err != nil {
		return nil, fmt.Errorf("ops load model: %w", err)
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, apperror.NotFound()
	}
	m, err := scanModel(rows.Scan)
	if err != nil {
		return nil, fmt.Errorf("ops load model: scan: %w", err)
	}
	return m, rows.Err()
}

// ---------------------------------------------------------------------------
// SetModelStatus — POST /ops/api/models/:id/status
// ---------------------------------------------------------------------------

// SetModelStatus applies the model lifecycle state machine under optimistic
// locking (ops-console §4.5, model-catalog §5, T-CAT-03):
//
//	active ↔ disabled, active → deprecated, deprecated → active | retired,
//	retired terminal.
//
// Illegal transitions are 409 invalid_state_transition; → retired requires
// now - deprecated_at >= RetireNoticeDays, else 409 retire_too_early; a stale
// version is 409 conflict. Entering deprecated records deprecated_at.
func (s *Service) SetModelStatus(ctx context.Context, actor Actor, in SetStatusInput) (*Model, error) {
	if !catalog.ValidStatus(in.Status) {
		return nil, apperror.ValidationFailed("status", "status must be one of active, disabled, deprecated, retired")
	}
	if in.Version <= 0 {
		return nil, apperror.ValidationFailed("version", "version is required")
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("ops set model status: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	before, err := s.loadModelForUpdate(ctx, tx, in.ID)
	if err != nil {
		return nil, err
	}
	if before.Version != in.Version {
		return nil, apperror.Conflict("The model has been modified by another request.")
	}
	if !catalog.AllowedTransition(before.Status, in.Status) {
		return nil, apperror.New("invalid_state_transition", "")
	}
	now := s.clk.Now()
	if in.Status == "retired" {
		if !catalog.RetireAllowed(before.DeprecatedAt, now, s.cfg.RetireNoticeDays) {
			return nil, apperror.New("retire_too_early", "")
		}
	}

	after := *before
	after.Status = in.Status
	after.Version = before.Version + 1
	after.UpdatedAt = now
	if in.Status == "deprecated" {
		after.DeprecatedAt = &now
	} else if before.Status == "deprecated" && in.Status == "active" {
		// Restoring a deprecated model clears the deprecation timestamp so a
		// future deprecation starts a fresh notice window.
		after.DeprecatedAt = nil
	}

	res, err := tx.ExecContext(ctx, `UPDATE models SET status = $1, deprecated_at = $2, version = $3, updated_at = $4
		WHERE id = $5 AND version = $6`,
		after.Status, after.DeprecatedAt, after.Version, now, in.ID, in.Version)
	if err != nil {
		return nil, fmt.Errorf("ops set model status: update: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, apperror.Conflict("The model has been modified by another request.")
	}

	beforeFields := map[string]any{"status": before.Status, "deprecated_at": formatTimePtr(before.DeprecatedAt)}
	afterFields := map[string]any{"status": after.Status, "deprecated_at": formatTimePtr(after.DeprecatedAt)}
	if err := s.audit.WriteOpsTx(ctx, tx, audit.Event{
		Actor: actor.opsActor(), Action: "model.status_changed", TargetType: "model", TargetID: in.ID,
		Before: beforeFields, After: afterFields,
		IP: actor.IP, UserAgent: actor.UserAgent, CreatedAt: now,
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("ops set model status: commit: %w", err)
	}
	s.bumpCatalogVersion(ctx)
	if prices, err := s.priceRows(ctx, s.db, in.ID); err == nil {
		after.Prices = prices
	}
	if cur, err := s.currentPrice(ctx, in.ID, now); err == nil {
		after.CurrentPrice = cur
	}
	return &after, nil
}

// ---------------------------------------------------------------------------
// ListModelPrices — GET /ops/api/models/:id/prices
// ---------------------------------------------------------------------------

// ListModelPrices lists a model's price versions ascending by effective_from
// (cursor pagination on (effective_from, id) ascending). 404 when the model
// does not exist.
func (s *Service) ListModelPrices(ctx context.Context, in ListPricesInput) (*PricePage, error) {
	limit, err := pageLimit(in.Limit)
	if err != nil {
		return nil, err
	}
	if _, err := s.loadModel(ctx, s.db, in.ModelID); err != nil {
		return nil, err
	}
	where := []string{"model_id = $1"}
	args := []any{in.ModelID}
	n := 2
	cursorTS, cursorID, hasCursor, err := decodeIDCursor(in.Cursor)
	if err != nil {
		return nil, err
	}
	if hasCursor {
		where = append(where, fmt.Sprintf("(effective_from, id) > ($%d, $%d)", n, n+1))
		args = append(args, cursorTS, cursorID)
		n += 2
	}
	query := fmt.Sprintf(`SELECT `+priceColumns+` FROM model_prices WHERE %s ORDER BY effective_from ASC, id ASC LIMIT $%d`,
		strings.Join(where, " AND "), n)
	args = append(args, limit+1)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("ops list prices: %w", err)
	}
	defer rows.Close()
	var prices []Price
	for rows.Next() {
		p, err := scanPrice(rows.Scan)
		if err != nil {
			return nil, err
		}
		prices = append(prices, *p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	page, next := pagination.PageFrom(prices, limit, func(p Price) string { return cursorKey(p.EffectiveFrom, p.ID) })
	return &PricePage{Items: page.Items, NextCursor: next}, nil
}

// ---------------------------------------------------------------------------
// AddModelPrice — POST /ops/api/models/:id/prices
// ---------------------------------------------------------------------------

// AddModelPrice appends one immutable price version (insert-only, never
// updates/deletes existing versions) and recomputes the adjacent half-open
// intervals [effective_from, effective_to) in the same transaction: the new
// row closes at the next version's effective_from, the previous row closes at
// the new row's effective_from (T-CAT-02, model-catalog §2). A duplicate
// effective_from for the same model is 409 conflict. effective_from may be in
// the past (backfill) or future. Amounts are integer micro-units per 1M tokens
// and must be non-negative.
func (s *Service) AddModelPrice(ctx context.Context, actor Actor, in AddPriceInput) (*Price, error) {
	if in.InputPrice < 0 {
		return nil, apperror.ValidationFailed("input_price", "input_price must be greater than or equal to 0")
	}
	if in.OutputPrice < 0 {
		return nil, apperror.ValidationFailed("output_price", "output_price must be greater than or equal to 0")
	}
	for _, opt := range []struct {
		name string
		v    *int64
	}{
		{"cache_read_price", in.CacheReadPrice},
		{"cache_write_price", in.CacheWritePrice},
		{"reasoning_price", in.ReasoningPrice},
	} {
		if opt.v != nil && *opt.v < 0 {
			return nil, apperror.ValidationFailed(opt.name, opt.name+" must be greater than or equal to 0")
		}
	}
	effectiveFrom, err := time.Parse(time.RFC3339, strings.TrimSpace(in.EffectiveFrom))
	if err != nil {
		return nil, apperror.ValidationFailed("effective_from", "effective_from must be an RFC 3339 timestamp")
	}
	effectiveFrom = effectiveFrom.UTC()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("ops add price: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	model, err := s.loadModelForUpdate(ctx, tx, in.ModelID)
	if err != nil {
		return nil, err
	}
	existing, err := s.priceRows(ctx, tx, in.ModelID)
	if err != nil {
		return nil, err
	}
	for _, p := range existing {
		if p.EffectiveFrom.Equal(effectiveFrom) {
			return nil, apperror.Conflict("A price version with this effective_from already exists.")
		}
	}

	now := s.clk.Now()
	newPrice := Price{
		ID:              ids.Real("mpx_"),
		InputPrice:      in.InputPrice,
		OutputPrice:     in.OutputPrice,
		CacheReadPrice:  in.CacheReadPrice,
		CacheWritePrice: in.CacheWritePrice,
		ReasoningPrice:  in.ReasoningPrice,
		EffectiveFrom:   effectiveFrom,
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO model_prices
		(id, model_id, input_price, output_price, cache_read_price, cache_write_price, reasoning_price, effective_from, effective_to, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NULL, $9)`,
		newPrice.ID, in.ModelID, newPrice.InputPrice, newPrice.OutputPrice,
		newPrice.CacheReadPrice, newPrice.CacheWritePrice, newPrice.ReasoningPrice,
		newPrice.EffectiveFrom, now); err != nil {
		if isUniqueViolation(err, "") || isExclusionViolation(err) {
			return nil, apperror.Conflict("A price version with this effective_from already exists.")
		}
		return nil, fmt.Errorf("ops add price: insert: %w", err)
	}

	// Recompute the adjacent half-open intervals: every row closes at the next
	// version's effective_from; the last row stays open-ended. The shared
	// catalog helper does the ordering/linking; effective_from is unique per
	// model, so it identifies each row.
	linked := catalog.LinkPriceIntervals(append(append([]catalog.Price{}, priceIntervals(existing)...),
		catalog.Price{EffectiveFrom: newPrice.EffectiveFrom}))
	endByFrom := make(map[int64]*time.Time, len(linked))
	for _, p := range linked {
		endByFrom[p.EffectiveFrom.UTC().UnixNano()] = p.EffectiveTo
	}
	for _, p := range existing {
		want := endByFrom[p.EffectiveFrom.UTC().UnixNano()]
		if sameTimePtr(p.EffectiveTo, want) {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE model_prices SET effective_to = $1 WHERE id = $2`, want, p.ID); err != nil {
			return nil, fmt.Errorf("ops add price: relink interval: %w", err)
		}
	}
	// The freshly inserted row starts with effective_to NULL; when a later
	// version exists (past backfill) it must close at the next version's
	// effective_from. Do it before commit so the deferred exclusion constraint
	// sees the final non-overlapping intervals.
	newPrice.EffectiveTo = endByFrom[newPrice.EffectiveFrom.UTC().UnixNano()]
	if newPrice.EffectiveTo != nil {
		if _, err := tx.ExecContext(ctx, `UPDATE model_prices SET effective_to = $1 WHERE id = $2`, newPrice.EffectiveTo, newPrice.ID); err != nil {
			return nil, fmt.Errorf("ops add price: close new interval: %w", err)
		}
	}
	newRow := &newPrice

	after := priceAuditFields(newRow)
	after["model_name"] = model.ModelName
	if err := s.audit.WriteOpsTx(ctx, tx, audit.Event{
		Actor: actor.opsActor(), Action: "model.price_added", TargetType: "model_price", TargetID: newPrice.ID,
		After: after, IP: actor.IP, UserAgent: actor.UserAgent, CreatedAt: now,
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("ops add price: commit: %w", err)
	}
	s.bumpCatalogVersion(ctx)
	return newRow, nil
}

// sameTimePtr reports whether two optional timestamps are both nil or equal.
func sameTimePtr(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

// priceIntervals converts ops prices to the shared catalog price shape for
// catalog.LinkPriceIntervals.
func priceIntervals(prices []Price) []catalog.Price {
	out := make([]catalog.Price, len(prices))
	for i, p := range prices {
		out[i] = catalog.Price{EffectiveFrom: p.EffectiveFrom, EffectiveTo: p.EffectiveTo}
	}
	return out
}
