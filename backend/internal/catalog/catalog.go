// Package catalog imports the initial model catalog seed (configs/models.yaml)
// into the models and model_prices tables (docs/data/model-catalog.md §1-§2,
// docs/operations/deployment.md §7).
//
// Seeding is a one-shot operation: it runs in a single transaction, skips
// models that already exist (matched by the immutable model_name) and writes
// one system-attributed ops_audit_events row per created model and price
// version (docs/operations/audit-and-privacy.md §8: actor=system, no IP/UA,
// model-whitelisted before/after).
package catalog

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"time"

	"github.com/oklog/ulid/v2"
	"gopkg.in/yaml.v3"
)

// Valid model statuses (docs/data/model-catalog.md §5).
var validStatuses = map[string]bool{
	"active": true, "disabled": true, "deprecated": true, "retired": true,
}

// Valid modalities are free-form capability tags; the documented examples are
// text, embeddings and image (model-catalog §1).

// File is the YAML seed file shape.
type File struct {
	Models []Model `yaml:"models"`
}

// Model is one catalog entry in the seed file.
type Model struct {
	ModelName       string   `yaml:"model_name"`
	Provider        string   `yaml:"provider"`
	RouterModelID   string   `yaml:"router_model_id"`
	Modalities      []string `yaml:"modalities"`
	ContextWindow   int      `yaml:"context_window"`
	MaxOutputTokens int      `yaml:"max_output_tokens"`
	Status          string   `yaml:"status"`
	Prices          []Price  `yaml:"prices"`
}

// Price is one price version in the seed file. Amounts are integer micro-units
// per 1M tokens (model-catalog §2).
type Price struct {
	InputPrice      int64      `yaml:"input_price"`
	OutputPrice     int64      `yaml:"output_price"`
	CacheReadPrice  *int64     `yaml:"cache_read_price"`
	CacheWritePrice *int64     `yaml:"cache_write_price"`
	ReasoningPrice  *int64     `yaml:"reasoning_price"`
	EffectiveFrom   time.Time  `yaml:"effective_from"`
	EffectiveTo     *time.Time `yaml:"effective_to"`
}

// ParseYAML decodes and validates a catalog seed document. Prices are sorted
// by effective_from. Their half-open intervals [from, to) must not overlap:
// when effective_to is omitted it is derived from the next version's
// effective_from (the last version stays open-ended); an explicit effective_to
// may be earlier than the next version's effective_from (a deliberate gap).
func ParseYAML(data []byte) ([]Model, error) {
	var f File
	if err := yaml.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("parse catalog yaml: %w", err)
	}
	if len(f.Models) == 0 {
		return nil, errors.New("catalog: no models defined")
	}

	seen := map[string]bool{}
	for i := range f.Models {
		m := &f.Models[i]
		label := m.ModelName
		if label == "" {
			label = fmt.Sprintf("models[%d]", i)
		}
		if m.ModelName == "" {
			return nil, fmt.Errorf("catalog: %s: model_name is required", label)
		}
		if seen[m.ModelName] {
			return nil, fmt.Errorf("catalog: duplicate model_name %q", m.ModelName)
		}
		seen[m.ModelName] = true
		if m.Provider == "" {
			return nil, fmt.Errorf("catalog: model %q: provider is required", m.ModelName)
		}
		if m.RouterModelID == "" {
			return nil, fmt.Errorf("catalog: model %q: router_model_id is required", m.ModelName)
		}
		if len(m.Modalities) == 0 {
			return nil, fmt.Errorf("catalog: model %q: modalities must not be empty", m.ModelName)
		}
		if m.ContextWindow <= 0 {
			return nil, fmt.Errorf("catalog: model %q: context_window must be positive", m.ModelName)
		}
		if m.MaxOutputTokens <= 0 {
			return nil, fmt.Errorf("catalog: model %q: max_output_tokens must be positive", m.ModelName)
		}
		if m.Status == "" {
			m.Status = "active"
		}
		if !validStatuses[m.Status] {
			return nil, fmt.Errorf("catalog: model %q: invalid status %q", m.ModelName, m.Status)
		}
		if err := normalizePrices(m); err != nil {
			return nil, err
		}
	}
	return f.Models, nil
}

func normalizePrices(m *Model) error {
	sort.SliceStable(m.Prices, func(i, j int) bool {
		return m.Prices[i].EffectiveFrom.Before(m.Prices[j].EffectiveFrom)
	})
	for i := range m.Prices {
		p := &m.Prices[i]
		if p.InputPrice < 0 {
			return fmt.Errorf("catalog: model %q: input_price must be non-negative", m.ModelName)
		}
		if p.OutputPrice < 0 {
			return fmt.Errorf("catalog: model %q: output_price must be non-negative", m.ModelName)
		}
		for _, opt := range []struct {
			name string
			v    *int64
		}{
			{"cache_read_price", p.CacheReadPrice},
			{"cache_write_price", p.CacheWritePrice},
			{"reasoning_price", p.ReasoningPrice},
		} {
			if opt.v != nil && *opt.v < 0 {
				return fmt.Errorf("catalog: model %q: %s must be non-negative", m.ModelName, opt.name)
			}
		}
		if p.EffectiveFrom.IsZero() {
			return fmt.Errorf("catalog: model %q: price effective_from is required", m.ModelName)
		}
		if i > 0 && p.EffectiveFrom.Equal(m.Prices[i-1].EffectiveFrom) {
			return fmt.Errorf("catalog: model %q: duplicate price effective_from %s", m.ModelName, p.EffectiveFrom.Format(time.RFC3339))
		}
		if p.EffectiveTo != nil && !p.EffectiveTo.After(p.EffectiveFrom) {
			return fmt.Errorf("catalog: model %q: price effective_to must be after effective_from", m.ModelName)
		}
		if i+1 < len(m.Prices) {
			next := m.Prices[i+1].EffectiveFrom
			// Derive the closing boundary from the next version when explicit
			// effective_to was omitted; explicit values may not overlap.
			if p.EffectiveTo == nil {
				p.EffectiveTo = &next
			} else if p.EffectiveTo.After(next) {
				return fmt.Errorf("catalog: model %q: price intervals overlap at %s", m.ModelName, next.Format(time.RFC3339))
			}
		}
	}
	return nil
}

// LoadFile reads and parses a catalog seed file from disk.
func LoadFile(path string) ([]Model, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read catalog seed %s: %w", path, err)
	}
	return ParseYAML(data)
}

// Result summarises a Seed run.
type Result struct {
	ModelsCreated int
	ModelsSkipped int
	PricesCreated int
}

// Seed imports the catalog entries into the database in one transaction.
// Models whose model_name already exists are skipped (their prices are left
// untouched); each created model and price version writes an ops_audit_events
// row with actor=system.
func Seed(ctx context.Context, db *sql.DB, entries []Model) (Result, error) {
	var res Result
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return res, fmt.Errorf("begin seed transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	for _, m := range entries {
		var existingID string
		err := tx.QueryRowContext(ctx, `SELECT id FROM models WHERE model_name = $1`, m.ModelName).Scan(&existingID)
		if err == nil {
			res.ModelsSkipped++
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return res, fmt.Errorf("look up model %q: %w", m.ModelName, err)
		}

		now := time.Now().UTC()
		modelID := "mdl_" + ulid.MustNew(ulid.Timestamp(now), rand.Reader).String()
		if _, err := tx.ExecContext(ctx, `INSERT INTO models
			(id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens, status)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			modelID, m.ModelName, m.Provider, m.RouterModelID, m.Modalities, m.ContextWindow, m.MaxOutputTokens, m.Status); err != nil {
			return res, fmt.Errorf("insert model %q: %w", m.ModelName, err)
		}
		res.ModelsCreated++

		after := map[string]any{
			"model_name":        m.ModelName,
			"provider":          m.Provider,
			"router_model_id":   m.RouterModelID,
			"modalities":        m.Modalities,
			"context_window":    m.ContextWindow,
			"max_output_tokens": m.MaxOutputTokens,
			"status":            m.Status,
		}
		if err := writeOpsAudit(ctx, tx, "model.created", "model", modelID, nil, after); err != nil {
			return res, err
		}

		for _, p := range m.Prices {
			priceID := "mpx_" + ulid.MustNew(ulid.Timestamp(now), rand.Reader).String()
			if _, err := tx.ExecContext(ctx, `INSERT INTO model_prices
				(id, model_id, input_price, output_price, cache_read_price, cache_write_price, reasoning_price, effective_from, effective_to)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
				priceID, modelID, p.InputPrice, p.OutputPrice, p.CacheReadPrice, p.CacheWritePrice, p.ReasoningPrice,
				p.EffectiveFrom, p.EffectiveTo); err != nil {
				return res, fmt.Errorf("insert price for model %q: %w", m.ModelName, err)
			}
			res.PricesCreated++

			priceAfter := map[string]any{
				"model_name":     m.ModelName,
				"effective_from": p.EffectiveFrom,
				"effective_to":   p.EffectiveTo,
				"input_price":    p.InputPrice,
				"output_price":   p.OutputPrice,
			}
			if p.CacheReadPrice != nil {
				priceAfter["cache_read_price"] = *p.CacheReadPrice
			}
			if p.CacheWritePrice != nil {
				priceAfter["cache_write_price"] = *p.CacheWritePrice
			}
			if p.ReasoningPrice != nil {
				priceAfter["reasoning_price"] = *p.ReasoningPrice
			}
			if err := writeOpsAudit(ctx, tx, "model.price_added", "model_price", priceID, nil, priceAfter); err != nil {
				return res, err
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return Result{}, fmt.Errorf("commit seed transaction: %w", err)
	}
	return res, nil
}

// writeOpsAudit inserts one ops_audit_events row for a system-attributed
// catalog change. before/after are whitelisted maps supplied by the caller and
// never contain credentials (docs/operations/audit-and-privacy.md §1.3, §8).
func writeOpsAudit(ctx context.Context, tx *sql.Tx, action, targetType, targetID string, before, after map[string]any) error {
	eventID := "oae_" + ulid.MustNew(ulid.Timestamp(time.Now().UTC()), rand.Reader).String()
	var beforeJSON, afterJSON any
	if before != nil {
		b, err := json.Marshal(before)
		if err != nil {
			return fmt.Errorf("marshal audit before: %w", err)
		}
		beforeJSON = string(b)
	}
	if after != nil {
		b, err := json.Marshal(after)
		if err != nil {
			return fmt.Errorf("marshal audit after: %w", err)
		}
		afterJSON = string(b)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO ops_audit_events
		(event_id, actor, action, target_type, target_id, before, after)
		VALUES ($1, 'system', $2, $3, $4, $5, $6)`,
		eventID, action, targetType, targetID, beforeJSON, afterJSON); err != nil {
		return fmt.Errorf("write ops audit %s: %w", action, err)
	}
	return nil
}
