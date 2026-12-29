package ptcost

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Version is one ModelPrice version (a model_prices row) with its half-open
// effective interval [EffectiveFrom, EffectiveTo); EffectiveTo is nil when
// the version is open-ended.
type Version struct {
	ID string
	Price
	EffectiveFrom time.Time
	EffectiveTo   *time.Time
}

// Snapshot builds the request-start cost snapshot of this price version with
// the model's pt 倍率. A nil *Version (no price version covers the request
// time) yields a snapshot with no price. Safe on a nil receiver so callers
// can write model.Price.Snapshot(model.PTMultiplierMicro).
func (v *Version) Snapshot(multiplierMicro int64) Snapshot {
	if v == nil {
		return Snapshot{MultiplierMicro: multiplierMicro}
	}
	p := v.Price
	return Snapshot{Price: &p, MultiplierMicro: multiplierMicro}
}

// QueryRower is the query surface shared by *sql.DB and *sql.Tx.
type QueryRower interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// PriceVersionAt returns the ModelPrice version covering at for modelID: the
// row whose half-open interval [effective_from, effective_to) contains at
// (open-ended when effective_to IS NULL), preferring the latest effective_from
// when more than one matches. ok is false when no version covers at.
//
// This is the single price-version lookup rule, shared by the gateway catalog
// snapshot (current price at snapshot load time) and the metering consumer
// (price version matched by event time) (T-MT-09, docs/data/model-catalog.md
// §2).
func PriceVersionAt(ctx context.Context, q QueryRower, modelID string, at time.Time) (Version, bool, error) {
	if q == nil {
		return Version{}, false, errors.New("ptcost: nil queryer")
	}
	var (
		v         Version
		cacheRead sql.NullInt64
		to        sql.NullTime
	)
	err := q.QueryRowContext(ctx, `
		SELECT id, input_price, output_price, cache_read_price, effective_from, effective_to
		FROM model_prices
		WHERE model_id = $1 AND effective_from <= $2 AND (effective_to IS NULL OR effective_to > $2)
		ORDER BY effective_from DESC LIMIT 1`, modelID, at.UTC()).
		Scan(&v.ID, &v.InputPrice, &v.OutputPrice, &cacheRead, &v.EffectiveFrom, &to)
	if errors.Is(err, sql.ErrNoRows) {
		return Version{}, false, nil
	}
	if err != nil {
		return Version{}, false, fmt.Errorf("ptcost: load price version for %s: %w", modelID, err)
	}
	if cacheRead.Valid {
		c := cacheRead.Int64
		v.CacheReadPrice = &c
	}
	if to.Valid {
		t := to.Time.UTC()
		v.EffectiveTo = &t
	}
	v.EffectiveFrom = v.EffectiveFrom.UTC()
	return v, true, nil
}

// Queryer is the query surface shared by *sql.DB and *sql.Tx.
type Queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// PriceVersionsAt returns the ModelPrice version covering at for every
// requested model in one query: the row whose half-open interval
// [effective_from, effective_to) contains at (open-ended when effective_to IS
// NULL). Models without a covering version are absent from the map.
//
// It is the batch form of PriceVersionAt used by the gateway catalog snapshot
// so a refresh stays one query instead of one per model.
func PriceVersionsAt(ctx context.Context, q Queryer, modelIDs []string, at time.Time) (map[string]Version, error) {
	if q == nil {
		return nil, errors.New("ptcost: nil queryer")
	}
	if len(modelIDs) == 0 {
		return map[string]Version{}, nil
	}
	rows, err := q.QueryContext(ctx, `
		SELECT DISTINCT ON (model_id)
		       model_id, id, input_price, output_price, cache_read_price, effective_from, effective_to
		FROM model_prices
		WHERE model_id = ANY($1) AND effective_from <= $2 AND (effective_to IS NULL OR effective_to > $2)
		ORDER BY model_id, effective_from DESC`, modelIDs, at.UTC())
	if err != nil {
		return nil, fmt.Errorf("ptcost: load price versions: %w", err)
	}
	defer rows.Close()
	out := make(map[string]Version, len(modelIDs))
	for rows.Next() {
		var (
			modelID   string
			v         Version
			cacheRead sql.NullInt64
			to        sql.NullTime
		)
		if err := rows.Scan(&modelID, &v.ID, &v.InputPrice, &v.OutputPrice, &cacheRead, &v.EffectiveFrom, &to); err != nil {
			return nil, fmt.Errorf("ptcost: scan price version: %w", err)
		}
		if cacheRead.Valid {
			c := cacheRead.Int64
			v.CacheReadPrice = &c
		}
		if to.Valid {
			t := to.Time.UTC()
			v.EffectiveTo = &t
		}
		v.EffectiveFrom = v.EffectiveFrom.UTC()
		out[modelID] = v
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
