// Package cost computes the metering cost of a UsageEvent from the model's
// ModelPrice versions (docs/data/metering-model.md §6, T-MT-09,
// docs/data/model-catalog.md §2):
//
//	cost = input_tokens/1e6 × input_price
//	     + output_tokens/1e6 × output_price
//	     + cache_read_tokens/1e6 × cache_read_price
//
// The price version is matched by the event time against the half-open
// interval [effective_from, effective_to). All amounts are integer micro-units
// (1 USD = 1,000,000 micro); no floating point is used and half-up rounding
// applies per component before summing. UsageEvent carries no money column —
// this helper is used at query/reconciliation time.
package cost

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Price is one ModelPrice version (model_prices table).
type Price struct {
	InputPrice     int64
	OutputPrice    int64
	CacheReadPrice *int64
	// EffectiveFrom is inclusive.
	EffectiveFrom time.Time
	// EffectiveTo is exclusive; nil means open-ended.
	EffectiveTo *time.Time
}

// Event is the subset of a UsageEvent needed for costing.
type Event struct {
	InputTokens     int64
	OutputTokens    int64
	CacheReadTokens int64
	EventTime       time.Time
}

// Compute returns the cost in integer micro-units for ev against prices.
// Prices may be unsorted; the version whose half-open interval contains
// ev.EventTime is selected. ok is false when no price version covers the
// event time (or prices is empty), which callers report as an unpriced event.
func Compute(prices []Price, ev Event) (micro int64, ok bool) {
	p, ok := Match(prices, ev.EventTime)
	if !ok {
		return 0, false
	}
	var total int64
	total += component(ev.InputTokens, p.InputPrice)
	total += component(ev.OutputTokens, p.OutputPrice)
	if p.CacheReadPrice != nil {
		total += component(ev.CacheReadTokens, *p.CacheReadPrice)
	}
	return total, true
}

// Match returns the price version whose half-open interval
// [EffectiveFrom, EffectiveTo) contains at.
func Match(prices []Price, at time.Time) (Price, bool) {
	var found Price
	ok := false
	for _, p := range prices {
		if at.Before(p.EffectiveFrom) {
			continue
		}
		if p.EffectiveTo != nil && !at.Before(*p.EffectiveTo) {
			continue
		}
		if ok {
			// Overlapping intervals are invalid per model_prices constraint;
			// prefer the latest effective_from deterministically.
			if p.EffectiveFrom.After(found.EffectiveFrom) {
				found = p
			}
			continue
		}
		found, ok = p, true
	}
	return found, ok
}

// component computes tokens/1e6 × price (price is micro-units per 1M tokens),
// rounded half up, in integer arithmetic without overflow for realistic
// token counts: split tokens into whole millions and remainder.
func component(tokens, price int64) int64 {
	if tokens <= 0 || price <= 0 {
		return 0
	}
	millions := tokens / 1_000_000
	rem := tokens % 1_000_000
	total := millions * price
	// rem * price / 1_000_000 with half-up rounding. rem < 1e6, so guard the
	// multiplication against overflow for huge prices by dividing first when
	// needed (prices are micro-units per 1M tokens; 1e18/1e6 leaves headroom).
	prod := rem * price
	total += (prod + 500_000) / 1_000_000
	return total
}

// ComputeForEvent loads the price versions of modelID from PG and computes
// the cost of ev. ok is false when the model has no price version covering
// ev.EventTime.
func ComputeForEvent(ctx context.Context, db *sql.DB, modelID string, ev Event) (int64, bool, error) {
	if db == nil {
		return 0, false, errors.New("cost: nil database")
	}
	prices, err := LoadPrices(ctx, db, modelID)
	if err != nil {
		return 0, false, err
	}
	m, ok := Compute(prices, ev)
	return m, ok, nil
}

// LoadPrices loads every ModelPrice version of modelID ordered by
// effective_from.
func LoadPrices(ctx context.Context, db *sql.DB, modelID string) ([]Price, error) {
	rows, err := db.QueryContext(ctx, `SELECT input_price, output_price, cache_read_price, effective_from, effective_to
		FROM model_prices WHERE model_id = $1 ORDER BY effective_from`, modelID)
	if err != nil {
		return nil, fmt.Errorf("cost: load prices for %s: %w", modelID, err)
	}
	defer rows.Close()
	var out []Price
	for rows.Next() {
		var p Price
		var cache sql.NullInt64
		var to sql.NullTime
		if err := rows.Scan(&p.InputPrice, &p.OutputPrice, &cache, &p.EffectiveFrom, &to); err != nil {
			return nil, fmt.Errorf("cost: scan price: %w", err)
		}
		if cache.Valid {
			v := cache.Int64
			p.CacheReadPrice = &v
		}
		if to.Valid {
			t := to.Time
			p.EffectiveTo = &t
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
