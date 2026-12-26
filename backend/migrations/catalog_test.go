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
