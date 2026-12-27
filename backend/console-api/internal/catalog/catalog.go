// Package catalog implements the console's read-only model catalog view
// (docs/api/console-api.md §2.8, §3; docs/data/model-catalog.md §4):
// callable models (`active` and `deprecated`) with the price version effective
// at the current time. router_model_id is never exposed.
package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/access"
	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/pagination"
	"github.com/poorCode/sass-platform/backend/internal/ptcalc"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
	"github.com/poorCode/sass-platform/backend/internal/sqllike"
)

// Sort values accepted by ListModels.
const (
	SortName  = "name"
	SortPrice = "price"
)

// Budget filter values accepted by ListModels: non_budget = pt_multiplier_micro
// is 0 (不扣预算模型); budget = multiplier > 0.
const (
	BudgetAll       = "all"
	BudgetNonBudget = "non_budget"
	BudgetBudget    = "budget"
)

// BillingUnit is the price unit returned in ModelItem.billing_unit.
const BillingUnit = "per_1m_tokens"

// Price is the current price version of a model (per 1M tokens, micro-units).
type Price struct {
	InputPrice      int64
	OutputPrice     int64
	CacheReadPrice  *int64
	CacheWritePrice *int64
	EffectiveFrom   time.Time
	EffectiveTo     *time.Time
}

// Model is the public catalog view (router_model_id is never loaded).
type Model struct {
	ModelName       string
	Provider        string
	Modalities      []string
	ContextWindow   int
	MaxOutputTokens int
	Status          string
	DeprecatedAt    *time.Time
	CreatedAt       time.Time
	Price           *Price
	// PTMultiplierMicro is the pt 倍率 in integer micro-units (1_000_000 =
	// 1.000000; 0 = 不扣预算模型).
	PTMultiplierMicro int64
	// PTPrices holds the discounted pt unit prices (current price ×
	// multiplier, half-up integer micro-units); nil when there is no current
	// price version.
	PTPrices *ptcalc.UnitPrices
}

// ListInput is the input of ListModels.
type ListInput struct {
	Q      string
	Limit  int
	Cursor string
	// Sort is "name" (default, model_name ascending) or "price" (current
	// input_price ascending, ties by model_name; models without a current
	// price sort last).
	Sort string
	// Budget is "all" (default), "non_budget" (multiplier 0) or "budget"
	// (multiplier > 0).
	Budget string
}

// PriceExtreme is one model's current input price (summary max/min).
type PriceExtreme struct {
	ModelName  string
	InputPrice int64
}

// Summary is GET /models/summary: callable model counts and the highest /
// lowest current input price (over callable models with a current price;
// ties pick the lexicographically smallest model_name; null when none).
type Summary struct {
	AvailableCount int64
	NonBudgetCount int64
	MaxInputPrice  *PriceExtreme
	MinInputPrice  *PriceExtreme
}

// ModelPage is one cursor page of models.
type ModelPage struct {
	Items      []Model
	NextCursor *string
}

// Service implements the model catalog read use case.
type Service struct {
	db  *sql.DB
	clk clock.Clock
}

// NewService creates the catalog Service.
func NewService(db *sql.DB, clk clock.Clock) *Service {
	if clk == nil {
		clk = clock.System{}
	}
	return &Service{db: db, clk: clk}
}

// ListModels returns callable models (active + deprecated), cursor-paginated,
// each with its current price version, pt multiplier and discounted pt unit
// prices. A non-empty Q matches model_name as a case-insensitive substring
// (ILIKE, wildcards escaped). Sort=price orders by the current input_price
// ascending then model_name (models without a current price last); the cursor
// encodes the sort key so pagination is stable. Budget filters by multiplier
// zero / non-zero.
func (s *Service) ListModels(ctx context.Context, sess *auth.Session, in ListInput) (*ModelPage, error) {
	if _, _, err := access.RequirePermission(ctx, s.db, sess, rbac.Read); err != nil {
		return nil, err
	}
	limit, lerr := pagination.CheckLimit(in.Limit)
	if lerr != nil {
		return nil, lerr
	}
	sortKey := in.Sort
	if sortKey == "" {
		sortKey = SortName
	}
	if sortKey != SortName && sortKey != SortPrice {
		return nil, apperror.ValidationFailed("sort", "sort must be one of name, price")
	}
	budget := in.Budget
	if budget == "" {
		budget = BudgetAll
	}
	switch budget {
	case BudgetAll, BudgetNonBudget, BudgetBudget:
	default:
		return nil, apperror.ValidationFailed("budget", "budget must be one of all, non_budget, budget")
	}

	var (
		afterPrice sql.NullInt64
		afterName  string
		hasCursor  bool
	)
	if in.Cursor != "" {
		raw, err := pagination.DecodeCursor(in.Cursor)
		if err != nil {
			return nil, pagination.CursorError()
		}
		if sortKey == SortPrice {
			if afterPrice, afterName, err = decodePriceCursor(raw); err != nil {
				return nil, pagination.CursorError()
			}
		} else {
			if afterName, err = decodeNameCursor(raw); err != nil {
				return nil, pagination.CursorError()
			}
		}
		hasCursor = true
	}
	var qPattern any
	if q := strings.TrimSpace(in.Q); q != "" {
		qPattern = sqllike.Contains(q)
	}

	now := s.clk.Now().UTC()
	var (
		query string
		args  []any
	)
	switch sortKey {
	case SortPrice:
		// The sort key is the current input price; models without a current
		// price version sort last (NULLS LAST) and tie-break by model_name.
		// A cursor carries (input_price, model_name) — the WHERE clause below
		// uses the same expression, so pages are stable even with ties.
		query = `
		SELECT m.model_name, m.provider, array_to_json(m.modalities)::text, m.context_window, m.max_output_tokens,
		       m.status, m.deprecated_at, m.created_at, m.pt_multiplier_micro,
		       p.input_price, p.output_price, p.cache_read_price, p.cache_write_price, p.effective_from, p.effective_to
		FROM models m
		LEFT JOIN model_prices p ON p.model_id = m.id
		  AND p.effective_from <= $1 AND (p.effective_to IS NULL OR p.effective_to > $1)
		WHERE m.status IN ('active', 'deprecated')
		  AND ($2::text IS NULL OR m.model_name ILIKE $2)
		  AND ($3 = '' OR m.pt_multiplier_micro = 0)
		  AND ($4 = '' OR m.pt_multiplier_micro > 0)
		  AND (NOT $5
		       OR ($6::bigint IS NULL AND p.input_price IS NULL AND m.model_name > $7)
		       OR ($6::bigint IS NOT NULL AND (p.input_price IS NULL OR p.input_price > $6 OR (p.input_price = $6 AND m.model_name > $7))))
		ORDER BY p.input_price ASC NULLS LAST, m.model_name ASC
		LIMIT $8`
		args = []any{now, qPattern, budgetFilter(budget, BudgetNonBudget), budgetFilter(budget, BudgetBudget),
			hasCursor, afterPrice, afterName, limit + 1}
	case SortName:
		after := ""
		if hasCursor {
			after = afterName
		}
		query = `
		SELECT m.model_name, m.provider, array_to_json(m.modalities)::text, m.context_window, m.max_output_tokens,
		       m.status, m.deprecated_at, m.created_at, m.pt_multiplier_micro,
		       p.input_price, p.output_price, p.cache_read_price, p.cache_write_price, p.effective_from, p.effective_to
		FROM models m
		LEFT JOIN model_prices p ON p.model_id = m.id
		  AND p.effective_from <= $1 AND (p.effective_to IS NULL OR p.effective_to > $1)
		WHERE m.status IN ('active', 'deprecated')
		  AND ($2 = '' OR m.model_name > $2)
		  AND ($3::text IS NULL OR m.model_name ILIKE $3)
		  AND ($4 = '' OR m.pt_multiplier_micro = 0)
		  AND ($5 = '' OR m.pt_multiplier_micro > 0)
		ORDER BY m.model_name ASC
		LIMIT $6`
		args = []any{now, after, qPattern, budgetFilter(budget, BudgetNonBudget), budgetFilter(budget, BudgetBudget), limit + 1}
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("catalog: list models: %w", err)
	}
	defer rows.Close()
	items := make([]Model, 0, limit)
	for rows.Next() {
		var (
			m          Model
			modalities string
			deprecated sql.NullTime
			inPrice    sql.NullInt64
			outPrice   sql.NullInt64
			cacheRead  sql.NullInt64
			cacheWrite sql.NullInt64
			effFrom    sql.NullTime
			effTo      sql.NullTime
		)
		if err := rows.Scan(&m.ModelName, &m.Provider, &modalities, &m.ContextWindow, &m.MaxOutputTokens,
			&m.Status, &deprecated, &m.CreatedAt, &m.PTMultiplierMicro,
			&inPrice, &outPrice, &cacheRead, &cacheWrite, &effFrom, &effTo); err != nil {
			return nil, fmt.Errorf("catalog: scan model: %w", err)
		}
		m.Modalities = decodeModalities(modalities)
		if deprecated.Valid {
			t := deprecated.Time
			m.DeprecatedAt = &t
		}
		if inPrice.Valid && effFrom.Valid {
			p := &Price{InputPrice: inPrice.Int64, OutputPrice: outPrice.Int64, EffectiveFrom: effFrom.Time}
			if cacheRead.Valid {
				v := cacheRead.Int64
				p.CacheReadPrice = &v
			}
			if cacheWrite.Valid {
				v := cacheWrite.Int64
				p.CacheWritePrice = &v
			}
			if effTo.Valid {
				t := effTo.Time
				p.EffectiveTo = &t
			}
			m.Price = p
			discounted := ptcalc.DiscountPrices(ptcalc.UnitPrices{
				Input:      p.InputPrice,
				Output:     p.OutputPrice,
				CacheRead:  p.CacheReadPrice,
				CacheWrite: p.CacheWritePrice,
			}, m.PTMultiplierMicro)
			m.PTPrices = &discounted
		}
		items = append(items, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("catalog: models rows: %w", err)
	}
	var next *string
	if len(items) > limit {
		items = items[:limit]
		last := items[len(items)-1]
		var raw string
		if sortKey == SortPrice {
			if last.Price == nil {
				raw = encodePriceCursor(nil, last.ModelName)
			} else {
				raw = encodePriceCursor(&last.Price.InputPrice, last.ModelName)
			}
		} else {
			raw = encodeNameCursor(last.ModelName)
		}
		c := pagination.EncodeCursor(raw)
		next = &c
	}
	return &ModelPage{Items: items, NextCursor: next}, nil
}

func budgetFilter(budget, want string) string {
	if budget == want {
		return want
	}
	return ""
}

// Cursor keys are tagged with their sort key so a cursor issued for one sort
// order is rejected (400 validation_failed param cursor) under the other:
//
//	name  -> "n:<model_name>"
//	price -> "p:<input_price>:<model_name>" or "p:~:<model_name>" (NULL sorts last)

func encodeNameCursor(modelName string) string {
	return "n:" + modelName
}

func decodeNameCursor(raw string) (string, error) {
	name, ok := strings.CutPrefix(raw, "n:")
	if !ok || name == "" {
		return "", pagination.ErrInvalidCursor
	}
	return name, nil
}

func encodePriceCursor(inputPrice *int64, modelName string) string {
	if inputPrice == nil {
		return "p:~:" + modelName
	}
	return "p:" + strconv.FormatInt(*inputPrice, 10) + ":" + modelName
}

func decodePriceCursor(raw string) (sql.NullInt64, string, error) {
	rest, ok := strings.CutPrefix(raw, "p:")
	if !ok {
		return sql.NullInt64{}, "", pagination.ErrInvalidCursor
	}
	price, name, ok := strings.Cut(rest, ":")
	if !ok || name == "" {
		return sql.NullInt64{}, "", pagination.ErrInvalidCursor
	}
	if price == "~" {
		return sql.NullInt64{}, name, nil
	}
	n, err := strconv.ParseInt(price, 10, 64)
	if err != nil || n < 0 {
		return sql.NullInt64{}, "", pagination.ErrInvalidCursor
	}
	return sql.NullInt64{Int64: n, Valid: true}, name, nil
}

// Summary returns the callable model counts and the highest / lowest current
// input price over callable models with a current price version (ties pick
// the lexicographically smallest model_name; null when no callable model has
// a price). Models without a current price are excluded from max/min only.
func (s *Service) Summary(ctx context.Context, sess *auth.Session) (*Summary, error) {
	if _, _, err := access.RequirePermission(ctx, s.db, sess, rbac.Read); err != nil {
		return nil, err
	}
	now := s.clk.Now().UTC()
	var sum Summary
	if err := s.db.QueryRowContext(ctx, `
		SELECT count(*),
		       count(*) FILTER (WHERE m.pt_multiplier_micro = 0)
		FROM models m
		WHERE m.status IN ('active', 'deprecated')`).Scan(&sum.AvailableCount, &sum.NonBudgetCount); err != nil {
		return nil, fmt.Errorf("catalog: summary counts: %w", err)
	}
	extreme := func(order string) (*PriceExtreme, error) {
		var e PriceExtreme
		err := s.db.QueryRowContext(ctx, `
			SELECT m.model_name, p.input_price
			FROM models m
			JOIN model_prices p ON p.model_id = m.id
			  AND p.effective_from <= $1 AND (p.effective_to IS NULL OR p.effective_to > $1)
			WHERE m.status IN ('active', 'deprecated')
			ORDER BY p.input_price `+order+`, m.model_name ASC
			LIMIT 1`, now).Scan(&e.ModelName, &e.InputPrice)
		if err == sql.ErrNoRows {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return &e, nil
	}
	var err error
	if sum.MaxInputPrice, err = extreme("DESC"); err != nil {
		return nil, fmt.Errorf("catalog: summary max input price: %w", err)
	}
	if sum.MinInputPrice, err = extreme("ASC"); err != nil {
		return nil, fmt.Errorf("catalog: summary min input price: %w", err)
	}
	return &sum, nil
}

// decodeModalities parses the PostgreSQL text[] literal ({a,b}) returned as
// JSON text by array_to_json.
func decodeModalities(s string) []string {
	var out []string
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		// Fallback for a raw "{a,b}" literal.
		trimmed := strings.Trim(s, "{}")
		if trimmed == "" {
			return []string{}
		}
		out = strings.Split(trimmed, ",")
	}
	if out == nil {
		out = []string{}
	}
	return out
}
