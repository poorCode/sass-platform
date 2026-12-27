package migrations_test

import (
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/dbtest"
)

func TestCatalog_ModelNameUniqueAndPricesNonOverlapping(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)

	mustExec(t, db, `INSERT INTO models (id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens)
		VALUES ('mdl_1', 'gpt-x', 'openai', 'router-gpt-x', ARRAY['text'], 128000, 4096)`)

	// model_name is globally unique.
	_, err := db.Exec(`INSERT INTO models (id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens)
		VALUES ('mdl_2', 'gpt-x', 'openai', 'router-gpt-x', ARRAY['text'], 128000, 4096)`)
	assertPgError(t, err, "23505", "")

	// First price version is open-ended.
	mustExec(t, db, `INSERT INTO model_prices (id, model_id, input_price, output_price, effective_from)
		VALUES ('mpx_1', 'mdl_1', 1000000, 2000000, '2026-01-01 00:00:00+00')`)

	// A newer version closes the previous row's interval in the same
	// transaction (ops-console §4.5); both exist side by side.
	addVersion := func(t *testing.T, id string, from, prevID, prevTo string) {
		t.Helper()
		tx, err := db.Begin()
		if err != nil {
			t.Fatalf("begin: %v", err)
		}
		defer tx.Rollback()
		if _, err := tx.Exec(`INSERT INTO model_prices (id, model_id, input_price, output_price, effective_from)
			VALUES ($1, 'mdl_1', 1500000, 3000000, $2)`, id, from); err != nil {
			t.Fatalf("insert price version %s: %v", id, err)
		}
		if _, err := tx.Exec(`UPDATE model_prices SET effective_to = $1 WHERE id = $2`, prevTo, prevID); err != nil {
			t.Fatalf("close previous price version %s: %v", prevID, err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("commit price version %s: %v", id, err)
		}
	}
	addVersion(t, "mpx_2", "2026-02-01 00:00:00+00", "mpx_1", "2026-02-01 00:00:00+00")

	// [2026-01-01, 2026-02-01) and [2026-02-01, ...) are adjacent, not overlapping:
	// a row at the boundary is accepted.
	addVersion(t, "mpx_3", "2026-03-01 00:00:00+00", "mpx_2", "2026-03-01 00:00:00+00")

	// An overlapping version is rejected by the exclusion constraint.
	_, err = db.Exec(`INSERT INTO model_prices (id, model_id, input_price, output_price, effective_from, effective_to)
		VALUES ('mpx_bad', 'mdl_1', 1, 1, '2026-01-15 00:00:00+00', '2026-01-20 00:00:00+00')`)
	assertPgError(t, err, "23P01", "")

	// Prices are non-negative integers in micro-units.
	_, err = db.Exec(`INSERT INTO model_prices (id, model_id, input_price, output_price, effective_from)
		VALUES ('mpx_neg', 'mdl_1', -1, 0, '2027-01-01 00:00:00+00')`)
	assertPgError(t, err, "23514", "")

	// Interval must be non-empty when closed.
	_, err = db.Exec(`INSERT INTO model_prices (id, model_id, input_price, output_price, effective_from, effective_to)
		VALUES ('mpx_empty', 'mdl_1', 1, 1, '2027-01-01 00:00:00+00', '2027-01-01 00:00:00+00')`)
	assertPgError(t, err, "23514", "")
}

// T-PQ-08 / T-PQ-10 (schema): models.pt_multiplier_micro is a non-negative
// integer micro-unit multiplier defaulting to 1_000_000 (1.000000); existing
// rows default to list price and 0 is allowed (不扣预算模型).
func TestCatalog_ModelPTMultiplierDefaultAndCheck(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)

	mustExec(t, db, `INSERT INTO models (id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens)
		VALUES ('mdl_pt1', 'pt-default', 'openai', 'router-pt-1', ARRAY['text'], 128000, 4096)`)

	var mult int64
	if err := db.QueryRow(`SELECT pt_multiplier_micro FROM models WHERE id = 'mdl_pt1'`).Scan(&mult); err != nil {
		t.Fatalf("select default pt_multiplier_micro: %v", err)
	}
	if mult != 1000000 {
		t.Fatalf("default pt_multiplier_micro = %d, want 1000000", mult)
	}

	// 0 = 不扣预算模型 is valid; a fractional multiplier is stored exactly.
	mustExec(t, db, `INSERT INTO models (id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens, pt_multiplier_micro)
		VALUES ('mdl_pt0', 'pt-zero', 'internal', 'router-pt-0', ARRAY['text'], 8000, 1000, 0),
		       ('mdl_ptf', 'pt-frac', 'openai', 'router-pt-f', ARRAY['text'], 8000, 1000, 1500000)`)
	if err := db.QueryRow(`SELECT pt_multiplier_micro FROM models WHERE id = 'mdl_ptf'`).Scan(&mult); err != nil || mult != 1500000 {
		t.Fatalf("pt_multiplier_micro = %d (%v), want 1500000", mult, err)
	}

	// Negative multipliers violate the CHECK constraint.
	_, err := db.Exec(`INSERT INTO models (id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens, pt_multiplier_micro)
		VALUES ('mdl_ptneg', 'pt-neg', 'openai', 'router-pt-n', ARRAY['text'], 8000, 1000, -1)`)
	assertPgError(t, err, "23514", "")
	_, err = db.Exec(`UPDATE models SET pt_multiplier_micro = -5 WHERE id = 'mdl_pt1'`)
	assertPgError(t, err, "23514", "")
}
