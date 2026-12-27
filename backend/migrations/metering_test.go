package migrations_test

import (
	"database/sql"
	"fmt"
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/dbtest"
)

func TestMetering_TablesExistAndUsageEventsPartitionByMonth(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)

	// Insert into the current month partition: the migration must provision
	// partitions covering the migration time (now), otherwise the service
	// cannot write until the partition manager runs.
	mustExec(t, db, `INSERT INTO usage_events
		(request_id, org_id, project_id, api_key_id, model_id, model_name,
		 input_tokens, output_tokens, cache_read_tokens, total_tokens, estimated, status, upstream_usage, event_time)
		VALUES ('req_1', 'org_x', 'prj_x', 'key_x', 'mdl_1', 'gpt-x', 10, 20, 0, 30, false, 'success', '{}'::jsonb, now())`)

	mustExec(t, db, `INSERT INTO call_records
		(request_id, org_id, project_id, api_key_id, endpoint, stream, http_status, latency_ms, metered, recorded_at)
		VALUES ('req_1', 'org_x', 'prj_x', 'key_x', '/v1/chat/completions', false, 200, 120, true, now())`)

	mustExec(t, db, `INSERT INTO usage_aggregates
		(granularity, bucket_start, org_id, project_id, api_key_id, model_id)
		VALUES ('hour', date_trunc('hour', now()), 'org_x', 'prj_x', 'key_x', 'mdl_1')`)

	// usage_events is partitioned by event_time: the parent itself is relkind 'p'.
	var kind string
	if err := db.QueryRow(`SELECT relkind FROM pg_class WHERE relname = 'usage_events'`).Scan(&kind); err != nil {
		t.Fatal(err)
	}
	if kind != "p" {
		t.Fatalf("usage_events relkind = %q, want partitioned table 'p'", kind)
	}
	for _, table := range []string{"call_records", "usage_aggregates"} {
		var k string
		if err := db.QueryRow(`SELECT relkind FROM pg_class WHERE relname = $1`, table).Scan(&k); err != nil {
			t.Fatal(err)
		}
		if k != "p" {
			t.Fatalf("%s relkind = %q, want 'p'", table, k)
		}
	}

	// A timestamp far beyond provisioned partitions fails: partitions are
	// never created automatically (ADR-0022 / T-AUD-05, same for metering).
	_, err := db.Exec(`INSERT INTO usage_events
		(request_id, org_id, project_id, api_key_id, model_id, model_name,
		 input_tokens, output_tokens, cache_read_tokens, total_tokens, estimated, status, event_time)
		VALUES ('req_far', 'org_x', 'prj_x', 'key_x', 'mdl_1', 'gpt-x', 0, 0, 0, 0, false, 'success', '2099-06-01 00:00:00+00')`)
	assertPgError(t, err, "23514", "no partition")
}

func TestMetering_NoForeignKeysToTenantMetadata(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)

	// ADR-0002: metering facts outlive tenant metadata, so metering tables
	// carry plain identifiers without FK constraints.
	for _, table := range []string{"usage_events", "call_records", "usage_aggregates", "usage_costs"} {
		var count int
		if err := db.QueryRow(`SELECT count(*) FROM pg_constraint
			WHERE conrelid = $1::regclass AND contype = 'f'`, table).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("%s has %d foreign keys; metering tables must not depend on tenant rows", table, count)
		}
	}
}

func TestMetering_DetailTablesAreAppendOnlyButAggregatesAreMutable(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)

	mustExec(t, db, `INSERT INTO usage_events
		(request_id, org_id, project_id, api_key_id, model_id, model_name,
		 input_tokens, output_tokens, cache_read_tokens, total_tokens, estimated, status, event_time)
		VALUES ('req_1', 'org_x', 'prj_x', 'key_x', 'mdl_1', 'gpt-x', 10, 20, 0, 30, false, 'success', now())`)
	mustExec(t, db, `INSERT INTO call_records
		(request_id, org_id, project_id, api_key_id, endpoint, stream, http_status, latency_ms, metered, recorded_at)
		VALUES ('req_1', 'org_x', 'prj_x', 'key_x', '/v1/chat/completions', false, 200, 120, true, now())`)
	mustExec(t, db, `INSERT INTO usage_aggregates
		(granularity, bucket_start, org_id, project_id, api_key_id, model_id, requests)
		VALUES ('hour', date_trunc('hour', now()), 'org_x', 'prj_x', 'key_x', 'mdl_1', 1)`)

	// Append-only guards fire even for the owner role.
	for _, stmt := range []string{
		`UPDATE usage_events SET total_tokens = 99 WHERE request_id = 'req_1'`,
		`DELETE FROM usage_events WHERE request_id = 'req_1'`,
		`UPDATE call_records SET http_status = 500 WHERE request_id = 'req_1'`,
		`DELETE FROM call_records WHERE request_id = 'req_1'`,
	} {
		_, err := db.Exec(stmt)
		assertPgError(t, err, "P0001", "append-only table")
	}

	// The application role may INSERT/SELECT metering details but not
	// UPDATE/DELETE/TRUNCATE them.
	if err := asRole(t, db, "sass_app", func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO usage_events
			(request_id, org_id, project_id, api_key_id, model_id, model_name,
			 input_tokens, output_tokens, cache_read_tokens, total_tokens, estimated, status, event_time)
			VALUES ('req_2', 'org_x', 'prj_x', 'key_x', 'mdl_1', 'gpt-x', 1, 1, 0, 2, false, 'success', now())`); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(`SELECT count(*) FROM usage_events`).Scan(&n); err != nil {
			return err
		}
		if n != 2 {
			return fmt.Errorf("sass_app sees %d usage_events, want 2", n)
		}
		// usage_aggregates is read/write: incremental upserts and daily rebuilds.
		if _, err := tx.Exec(`UPDATE usage_aggregates SET requests = requests + 1`); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM usage_aggregates`); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatalf("sass_app metering access: %v", err)
	}

	for _, stmt := range []string{
		`UPDATE usage_events SET total_tokens = 99`,
		`DELETE FROM usage_events`,
		`TRUNCATE usage_events`,
		`UPDATE call_records SET http_status = 500`,
		`DELETE FROM call_records`,
		`TRUNCATE call_records`,
	} {
		err := asRole(t, db, "sass_app", func(tx *sql.Tx) error {
			_, err := tx.Exec(stmt)
			return err
		})
		assertPgError(t, err, "42501", "permission denied")
	}
}

// T-MT-02 contract (metering-model §5): request_id is the idempotency key and
// the consumer dedups with `INSERT ... ON CONFLICT (request_id) DO NOTHING`.
// PostgreSQL requires the partition key in every unique constraint of a
// partitioned table, so request_id uniqueness lives in the small unpartitioned
// registry tables usage_event_keys / call_record_keys, while the detail
// tables are keyed by (request_id, <time column>).
func TestMetering_RequestIDIdempotencyKeysAreGloballyUnique(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)

	// The documented consumer statement must be valid SQL on the public schema.
	insert := func(reqID, table string) (int64, error) {
		var res sql.Result
		var err error
		switch table {
		case "usage_event_keys":
			res, err = db.Exec(`INSERT INTO usage_event_keys (request_id, event_time)
				VALUES ($1, '2026-12-05 00:00:00+00') ON CONFLICT (request_id) DO NOTHING`, reqID)
		case "call_record_keys":
			res, err = db.Exec(`INSERT INTO call_record_keys (request_id, recorded_at)
				VALUES ($1, '2026-12-05 00:00:00+00') ON CONFLICT (request_id) DO NOTHING`, reqID)
		}
		if err != nil {
			return 0, err
		}
		return res.RowsAffected()
	}

	for _, table := range []string{"usage_event_keys", "call_record_keys"} {
		// First delivery inserts; the redelivery (same request_id, potentially
		// with a different time) is rejected by the request_id primary key.
		n, err := insert("req_same", table)
		if err != nil {
			t.Fatalf("%s first insert: %v", table, err)
		}
		if n != 1 {
			t.Fatalf("%s first insert affected %d rows, want 1", table, n)
		}
		n, err = insert("req_same", table)
		if err != nil {
			t.Fatalf("%s duplicate insert: %v", table, err)
		}
		if n != 0 {
			t.Fatalf("%s duplicate insert affected %d rows, want 0", table, n)
		}
		var count int
		if err := db.QueryRow(`SELECT count(*) FROM ` + table + ` WHERE request_id = 'req_same'`).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Fatalf("%s holds %d rows for req_same, want 1", table, count)
		}
	}

	// The detail tables keep a composite primary key and accept the detail
	// insert with ON CONFLICT DO NOTHING for normal redelivery (same time).
	mustExec(t, db, `INSERT INTO usage_events
		(request_id, org_id, project_id, api_key_id, model_id, model_name,
		 input_tokens, output_tokens, cache_read_tokens, total_tokens, estimated, status, event_time)
		VALUES ('req_same', 'org_x', 'prj_x', 'key_x', 'mdl_1', 'gpt-x', 1, 1, 0, 2, false, 'success', '2026-12-05 00:00:00+00')
		ON CONFLICT DO NOTHING`)
	mustExec(t, db, `INSERT INTO usage_events
		(request_id, org_id, project_id, api_key_id, model_id, model_name,
		 input_tokens, output_tokens, cache_read_tokens, total_tokens, estimated, status, event_time)
		VALUES ('req_same', 'org_x', 'prj_x', 'key_x', 'mdl_1', 'gpt-x', 1, 1, 0, 2, false, 'success', '2026-12-05 00:00:00+00')
		ON CONFLICT DO NOTHING`)
	var detailCount int
	if err := db.QueryRow(`SELECT count(*) FROM usage_events WHERE request_id = 'req_same'`).Scan(&detailCount); err != nil {
		t.Fatal(err)
	}
	if detailCount != 1 {
		t.Fatalf("usage_events holds %d rows for redelivered req_same, want 1", detailCount)
	}
}
