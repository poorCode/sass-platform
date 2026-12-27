package migrations_test

import (
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/dbtest"
)

// T-PQ-04 schema: attribution columns on the metering fact tables and the
// user_id dimension in the usage_aggregates primary key.
func TestPersonalAttribution_ColumnsAndAggregatesPrimaryKey(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)

	column := func(table, name string) (dataType string, notNull bool, ok bool) {
		t.Helper()
		var nullable string
		var defaultVal sql.NullString
		err := db.QueryRow(`SELECT data_type, is_nullable, column_default FROM information_schema.columns
			WHERE table_schema = 'public' AND table_name = $1 AND column_name = $2`, table, name).
			Scan(&dataType, &nullable, &defaultVal)
		if err == sql.ErrNoRows {
			return "", false, false
		}
		if err != nil {
			t.Fatalf("look up %s.%s: %v", table, name, err)
		}
		_ = defaultVal
		return dataType, nullable == "NO", true
	}

	// usage_events and call_records: nullable user_id (personal key attribution).
	for _, table := range []string{"usage_events", "call_records"} {
		dt, notNull, ok := column(table, "user_id")
		if !ok || dt != "text" || notNull {
			t.Errorf("%s.user_id = (%q, notNull=%v, ok=%v), want nullable text", table, dt, notNull, ok)
		}
	}

	// usage_aggregates: user_id NOT NULL DEFAULT '' in the primary key.
	dt, notNull, ok := column("usage_aggregates", "user_id")
	if !ok || dt != "text" || !notNull {
		t.Fatalf("usage_aggregates.user_id = (%q, notNull=%v, ok=%v), want NOT NULL text", dt, notNull, ok)
	}
	var defaultExpr string
	if err := db.QueryRow(`SELECT column_default FROM information_schema.columns
		WHERE table_schema = 'public' AND table_name = 'usage_aggregates' AND column_name = 'user_id'`).Scan(&defaultExpr); err != nil {
		t.Fatal(err)
	}
	if defaultExpr != "''::text" {
		t.Errorf("usage_aggregates.user_id default = %q, want ''::text", defaultExpr)
	}
	// Primary key columns in key order.
	rows, err := db.Query(`SELECT a.attname
		FROM pg_index i
		JOIN pg_class c ON c.oid = i.indrelid
		JOIN pg_attribute a ON a.attrelid = c.oid AND a.attnum = ANY(i.indkey)
		WHERE c.relname = 'usage_aggregates' AND i.indisprimary
		ORDER BY array_position(i.indkey, a.attnum)`)
	if err != nil {
		t.Fatal(err)
	}
	var pk []string
	for rows.Next() {
		var col string
		if err := rows.Scan(&col); err != nil {
			t.Fatal(err)
		}
		pk = append(pk, col)
	}
	_ = rows.Close()
	wantPK := []string{"granularity", "bucket_start", "project_id", "api_key_id", "model_id", "user_id"}
	if len(pk) != len(wantPK) {
		t.Fatalf("usage_aggregates primary key = %v, want %v", pk, wantPK)
	}
	for i := range wantPK {
		if pk[i] != wantPK[i] {
			t.Fatalf("usage_aggregates primary key = %v, want %v", pk, wantPK)
		}
	}
	// Every partition child carries the new primary key index as well, and
	// rows with different user_id values coexist while the same dimension set
	// is rejected.
	mustExec(t, db, `INSERT INTO usage_aggregates (granularity, bucket_start, org_id, project_id, api_key_id, model_id, user_id)
		VALUES ('day', date_trunc('month', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC', 'org_a', 'prj_a', 'key_a', 'mdl_a', '')`)
	mustExec(t, db, `INSERT INTO usage_aggregates (granularity, bucket_start, org_id, project_id, api_key_id, model_id, user_id)
		VALUES ('day', date_trunc('month', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC', 'org_a', 'prj_a', 'key_a', 'mdl_a', 'usr_a')`)
	_, err = db.Exec(`INSERT INTO usage_aggregates (granularity, bucket_start, org_id, project_id, api_key_id, model_id, user_id)
		VALUES ('day', date_trunc('month', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC', 'org_a', 'prj_a', 'key_a', 'mdl_a', 'usr_a')`)
	assertPgError(t, err, "23505", "")

	// Per-user index on usage_events exists (partial index on user_id).
	var idxCount int
	if err := db.QueryRow(`SELECT count(*) FROM pg_indexes WHERE schemaname = 'public'
		AND tablename = 'usage_events' AND indexdef ILIKE '%user_id%'`).Scan(&idxCount); err != nil {
		t.Fatal(err)
	}
	if idxCount == 0 {
		t.Error("usage_events has no index covering user_id")
	}
	// Per-user aggregate index.
	if err := db.QueryRow(`SELECT count(*) FROM pg_indexes WHERE schemaname = 'public'
		AND tablename = 'usage_aggregates' AND indexdef ILIKE '%user_id%' AND indexdef NOT ILIKE '%PRIMARY KEY%'`).Scan(&idxCount); err != nil {
		t.Fatal(err)
	}
	if idxCount == 0 {
		t.Error("usage_aggregates has no non-PK index covering user_id")
	}
}

// T-PQ-04 schema: usage_costs pt ledger is a monthly RANGE partitioned
// append-only table keyed by (request_id, event_time), provisioned for the
// current and next month, with CHECK constraints on the non-negative
// micro-unit columns and no FK to tenant metadata (ADR-0002).
func TestUsageCosts_LedgerSchemaPartitionsAndAppendOnly(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)

	var kind string
	if err := db.QueryRow(`SELECT relkind FROM pg_class WHERE relname = 'usage_costs'`).Scan(&kind); err != nil {
		t.Fatalf("look up usage_costs: %v", err)
	}
	if kind != "p" {
		t.Fatalf("usage_costs relkind = %q, want partitioned table 'p'", kind)
	}

	// Columns match the ledger contract.
	wantCols := map[string]string{
		"request_id": "text", "event_time": "timestamp with time zone",
		"org_id": "text", "project_id": "text", "api_key_id": "text", "user_id": "text",
		"model_id": "text", "model_name": "text",
		"list_cost_micro": "bigint", "multiplier_micro": "bigint", "pt_micro": "bigint",
		"price_version_id": "text", "created_at": "timestamp with time zone",
	}
	rows, err := db.Query(`SELECT column_name, data_type FROM information_schema.columns
		WHERE table_schema = 'public' AND table_name = 'usage_costs'`)
	if err != nil {
		t.Fatal(err)
	}
	gotCols := map[string]string{}
	for rows.Next() {
		var name, dt string
		if err := rows.Scan(&name, &dt); err != nil {
			t.Fatal(err)
		}
		gotCols[name] = dt
	}
	_ = rows.Close()
	for name, dt := range wantCols {
		if gotCols[name] != dt {
			t.Errorf("usage_costs.%s = %q, want %q", name, gotCols[name], dt)
		}
	}
	var userNullable string
	if err := db.QueryRow(`SELECT is_nullable FROM information_schema.columns
		WHERE table_schema = 'public' AND table_name = 'usage_costs' AND column_name = 'user_id'`).Scan(&userNullable); err != nil {
		t.Fatal(err)
	}
	if userNullable != "YES" {
		t.Error("usage_costs.user_id must be nullable")
	}
	if err := db.QueryRow(`SELECT is_nullable FROM information_schema.columns
		WHERE table_schema = 'public' AND table_name = 'usage_costs' AND column_name = 'price_version_id'`).Scan(&userNullable); err != nil || userNullable != "YES" {
		t.Errorf("usage_costs.price_version_id nullable = %q (%v), want YES", userNullable, err)
	}

	// Primary key (request_id, event_time) in key order.
	pkRows, err := db.Query(`SELECT a.attname FROM pg_index i
		JOIN pg_class c ON c.oid = i.indrelid
		JOIN pg_attribute a ON a.attrelid = c.oid AND a.attnum = ANY(i.indkey)
		WHERE c.relname = 'usage_costs' AND i.indisprimary
		ORDER BY array_position(i.indkey, a.attnum)`)
	if err != nil {
		t.Fatal(err)
	}
	var pk []string
	for pkRows.Next() {
		var col string
		if err := pkRows.Scan(&col); err != nil {
			t.Fatal(err)
		}
		pk = append(pk, col)
	}
	_ = pkRows.Close()
	if len(pk) != 2 || pk[0] != "request_id" || pk[1] != "event_time" {
		t.Fatalf("usage_costs primary key = %v, want [request_id event_time]", pk)
	}

	// Partitions for the current and next month exist (provisioned by the
	// migration like usage_events).
	now := time.Now().UTC()
	cur := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	for _, m := range []time.Time{cur, cur.AddDate(0, 1, 0)} {
		name := "usage_costs_" + m.Format("2006_01")
		var n int
		if err := db.QueryRow(`SELECT count(*) FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid
			WHERE i.inhparent = 'usage_costs'::regclass AND c.relname = $1`, name).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Errorf("missing partition %s", name)
		}
	}

	// Insert into the current month; a far-future timestamp fails loudly (no
	// default partition, ADR-0005).
	mustExec(t, db, `INSERT INTO usage_costs
		(request_id, event_time, org_id, project_id, api_key_id, user_id, model_id, model_name,
		 list_cost_micro, multiplier_micro, pt_micro, price_version_id)
		VALUES ('req_c1', now(), 'org_x', 'prj_x', 'key_x', NULL, 'mdl_1', 'gpt-x', 1500000, 1000000, 1500000, 'mpr_1')`)
	_, err = db.Exec(`INSERT INTO usage_costs
		(request_id, event_time, org_id, project_id, api_key_id, model_id, model_name,
		 list_cost_micro, multiplier_micro, pt_micro)
		VALUES ('req_far', '2099-06-01 00:00:00+00', 'org_x', 'prj_x', 'key_x', 'mdl_1', 'gpt-x', 1, 1, 1)`)
	assertPgError(t, err, "23514", "no partition")

	// CHECK constraints reject negative micro-unit values.
	for _, q := range []string{
		`INSERT INTO usage_costs (request_id, event_time, org_id, project_id, api_key_id, model_id, model_name, list_cost_micro, multiplier_micro, pt_micro)
			VALUES ('req_neg1', now(), 'org_x', 'prj_x', 'key_x', 'mdl_1', 'gpt-x', -1, 1, 1)`,
		`INSERT INTO usage_costs (request_id, event_time, org_id, project_id, api_key_id, model_id, model_name, list_cost_micro, multiplier_micro, pt_micro)
			VALUES ('req_neg2', now(), 'org_x', 'prj_x', 'key_x', 'mdl_1', 'gpt-x', 1, -1, 1)`,
		`INSERT INTO usage_costs (request_id, event_time, org_id, project_id, api_key_id, model_id, model_name, list_cost_micro, multiplier_micro, pt_micro)
			VALUES ('req_neg3', now(), 'org_x', 'prj_x', 'key_x', 'mdl_1', 'gpt-x', 1, 1, -1)`,
	} {
		_, err := db.Exec(q)
		assertPgError(t, err, "23514", "")
	}

	// No FK to tenant metadata.
	var fkCount int
	if err := db.QueryRow(`SELECT count(*) FROM pg_constraint WHERE conrelid = 'usage_costs'::regclass AND contype = 'f'`).Scan(&fkCount); err != nil {
		t.Fatal(err)
	}
	if fkCount != 0 {
		t.Fatalf("usage_costs has %d foreign keys; ledger facts must not depend on tenant rows", fkCount)
	}
	// Indexes (org_id, user_id, event_time) and (org_id, event_time).
	for _, wantIdx := range []string{"org_id, user_id, event_time", "org_id, event_time"} {
		var n int
		if err := db.QueryRow(`SELECT count(*) FROM pg_indexes WHERE schemaname = 'public' AND tablename = 'usage_costs'
			AND indexdef ILIKE '%' || $1 || '%'`, wantIdx).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			t.Errorf("usage_costs lacks index on (%s)", wantIdx)
		}
	}

	// Append-only guards fire even for the owner role.
	for _, stmt := range []string{
		`UPDATE usage_costs SET pt_micro = 99 WHERE request_id = 'req_c1'`,
		`DELETE FROM usage_costs WHERE request_id = 'req_c1'`,
		`TRUNCATE usage_costs`,
	} {
		_, err := db.Exec(stmt)
		assertPgError(t, err, "P0001", "append-only table")
	}

	// The application role may INSERT/SELECT usage_costs (and its partition)
	// but cannot UPDATE/DELETE/TRUNCATE.
	if err := asRole(t, db, "sass_app", func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO usage_costs
			(request_id, event_time, org_id, project_id, api_key_id, model_id, model_name,
			 list_cost_micro, multiplier_micro, pt_micro)
			VALUES ('req_app', now(), 'org_x', 'prj_x', 'key_x', 'mdl_1', 'gpt-x', 10, 1000000, 10)`); err != nil {
			return fmt.Errorf("sass_app insert usage_costs: %w", err)
		}
		var n int
		if err := tx.QueryRow(`SELECT count(*) FROM usage_costs WHERE request_id = 'req_app'`).Scan(&n); err != nil {
			return err
		}
		if n != 1 {
			return fmt.Errorf("sass_app sees %d usage_costs rows, want 1", n)
		}
		return nil
	}); err != nil {
		t.Fatalf("sass_app usage_costs access: %v", err)
	}
	for _, stmt := range []string{
		`UPDATE usage_costs SET pt_micro = 99`,
		`DELETE FROM usage_costs`,
		`TRUNCATE usage_costs`,
	} {
		err := asRole(t, db, "sass_app", func(tx *sql.Tx) error {
			_, err := tx.Exec(stmt)
			return err
		})
		assertPgError(t, err, "42501", "permission denied")
	}
}
