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
	"strings"
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/access"
	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/pagination"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
	"github.com/poorCode/sass-platform/backend/internal/sqllike"
)

// BillingUnit is the price unit returned in ModelItem.billing_unit.
const BillingUnit = "per_1m_tokens"

// Price is the current price version of a model (per 1M tokens, micro-units).
type Price struct {
	InputPrice     int64
	OutputPrice    int64
	CacheReadPrice *int64
	EffectiveFrom  time.Time
	EffectiveTo    *time.Time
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
}

// ListInput is the input of ListModels.
type ListInput struct {
	Q      string
	Limit  int
	Cursor string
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

// ListModels returns callable models (active + deprecated) ordered by
// model_name ascending, cursor-paginated, each with its current price version.
// A non-empty Q matches model_name as a case-insensitive substring (ILIKE,
// wildcards escaped).
func (s *Service) ListModels(ctx context.Context, sess *auth.Session, in ListInput) (*ModelPage, error) {
	if _, _, err := access.RequirePermission(ctx, s.db, sess, rbac.Read); err != nil {
		return nil, err
	}
	limit, lerr := pagination.CheckLimit(in.Limit)
	if lerr != nil {
		return nil, lerr
	}
	after := ""
	if in.Cursor != "" {
		v, err := pagination.DecodeCursor(in.Cursor)
		if err != nil {
			return nil, pagination.CursorError()
		}
		after = v
	}
	var qPattern any
	if q := strings.TrimSpace(in.Q); q != "" {
		qPattern = sqllike.Contains(q)
	}
	now := s.clk.Now().UTC()
	rows, err := s.db.QueryContext(ctx, `
		SELECT m.model_name, m.provider, array_to_json(m.modalities)::text, m.context_window, m.max_output_tokens,
		       m.status, m.deprecated_at, m.created_at,
		       p.input_price, p.output_price, p.cache_read_price, p.effective_from, p.effective_to
		FROM models m
		LEFT JOIN model_prices p ON p.model_id = m.id
		  AND p.effective_from <= $1 AND (p.effective_to IS NULL OR p.effective_to > $1)
		WHERE m.status IN ('active', 'deprecated')
		  AND ($2 = '' OR m.model_name > $2)
		  AND ($3::text IS NULL OR m.model_name ILIKE $3)
		ORDER BY m.model_name ASC
		LIMIT $4`, now, after, qPattern, limit+1)
	if err != nil {
		return nil, fmt.Errorf("catalog: list models: %w", err)
	}
	defer rows.Close()
	items := make([]Model, 0, limit)
	for rows.Next() {
		var m Model
		var modalities string
		var deprecatedAt sql.NullTime
		var inPrice, outPrice sql.NullInt64
		var cacheRead sql.NullInt64
		var effFrom sql.NullTime
		var effTo sql.NullTime
		if err := rows.Scan(&m.ModelName, &m.Provider, &modalities, &m.ContextWindow, &m.MaxOutputTokens,
			&m.Status, &deprecatedAt, &m.CreatedAt,
			&inPrice, &outPrice, &cacheRead, &effFrom, &effTo); err != nil {
			return nil, fmt.Errorf("catalog: scan model: %w", err)
		}
		m.Modalities = decodeModalities(modalities)
		if deprecatedAt.Valid {
			t := deprecatedAt.Time
			m.DeprecatedAt = &t
		}
		if inPrice.Valid && effFrom.Valid {
			p := &Price{InputPrice: inPrice.Int64, OutputPrice: outPrice.Int64, EffectiveFrom: effFrom.Time}
			if cacheRead.Valid {
				v := cacheRead.Int64
				p.CacheReadPrice = &v
			}
			if effTo.Valid {
				t := effTo.Time
				p.EffectiveTo = &t
			}
			m.Price = p
		}
		items = append(items, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("catalog: models rows: %w", err)
	}
	var next *string
	if len(items) > limit {
		items = items[:limit]
		c := pagination.EncodeCursor(items[len(items)-1].ModelName)
		next = &c
	}
	return &ModelPage{Items: items, NextCursor: next}, nil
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
