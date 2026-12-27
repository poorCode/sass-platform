package partition_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/partition"
)

func hasPartition(t *testing.T, db *sql.DB, parent, child string) bool {
	t.Helper()
	var n int
	err := db.QueryRow(`SELECT count(*) FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid
		WHERE i.inhparent = $1::regclass AND c.relname = $2`, parent, child).Scan(&n)
	if err != nil {
		t.Fatalf("check partition %s of %s: %v", child, parent, err)
	}
	return n == 1
}

func partitionBounds(t *testing.T, db *sql.DB, child string) (from, to time.Time) {
	t.Helper()
	err := db.QueryRow(`SELECT
		substring(pg_get_expr(c.relpartbound, c.oid) from 'FROM \(''([^'']+)''\)')::timestamptz,
		substring(pg_get_expr(c.relpartbound, c.oid) from 'TO \(''([^'']+)''\)')::timestamptz
		FROM pg_class c WHERE c.relname = $1`, child).Scan(&from, &to)
	if err != nil {
		t.Fatalf("read bounds of %s: %v", child, err)
	}
	return from, to
}

func TestEnsureMonth_CreatesMonthlyPartitionAndIsIdempotent(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	ctx := context.Background()

	month := time.Date(2031, 5, 15, 12, 34, 56, 0, time.UTC) // mid-month input normalises to the month
	created, err := partition.EnsureMonth(ctx, db, "audit_events", month)
	if err != nil {
		t.Fatalf("EnsureMonth: %v", err)
	}
	if !created {
		t.Fatal("first EnsureMonth: created = false, want true")
	}
	from, to := partitionBounds(t, db, "audit_events_2031_05")
	wantFrom := time.Date(2031, 5, 1, 0, 0, 0, 0, time.UTC)
	wantTo := time.Date(2031, 6, 1, 0, 0, 0, 0, time.UTC)
	if !from.Equal(wantFrom) || !to.Equal(wantTo) {
		t.Fatalf("bounds = [%s, %s), want [%s, %s)", from, to, wantFrom, wantTo)
	}

	// The new partition is directly writable.
	_, err = db.Exec(`INSERT INTO audit_events (event_id, org_id, actor, action, target_type, target_id, created_at)
		VALUES ('aev_2031', 'org_a', 'usr_1', 'org.renamed', 'org', 'org_a', '2031-05-10 00:00:00+00')`)
	if err != nil {
		t.Fatalf("insert into new partition: %v", err)
	}

	// Second call is a no-op.
	created, err = partition.EnsureMonth(ctx, db, "audit_events", month)
	if err != nil {
		t.Fatalf("second EnsureMonth: %v", err)
	}
	if created {
		t.Fatal("second EnsureMonth: created = true, want false")
	}

	// Unknown tables are rejected (the table name is interpolated into DDL).
	if _, err := partition.EnsureMonth(ctx, db, "audit_events; DROP TABLE users", month); err == nil {
		t.Fatal("EnsureMonth accepted an unknown table name")
	}
}

func TestEnsureMonth_RestrictedTablesKeepAppendOnlyGrantsAndTriggers(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	ctx := context.Background()

	month := time.Date(2031, 7, 1, 0, 0, 0, 0, time.UTC)
	for _, table := range []string{"audit_events", "ops_audit_events", "usage_events", "call_records", "usage_costs"} {
		if _, err := partition.EnsureMonth(ctx, db, table, month); err != nil {
			t.Fatalf("EnsureMonth(%s): %v", table, err)
		}
	}

	// sass_app can INSERT/SELECT the new audit partition ...
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`SET LOCAL ROLE sass_app`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`INSERT INTO audit_events (event_id, org_id, actor, action, target_type, target_id, created_at)
		VALUES ('aev_app', 'org_a', 'usr_1', 'org.renamed', 'org', 'org_a', '2031-07-05 00:00:00+00')`); err != nil {
		t.Fatalf("sass_app insert into new partition: %v", err)
	}
	if _, err := tx.Exec(`INSERT INTO usage_costs
		(request_id, event_time, org_id, project_id, api_key_id, model_id, model_name, list_cost_micro, multiplier_micro, pt_micro)
		VALUES ('req_app', '2031-07-05 00:00:00+00', 'org_a', 'prj_a', 'key_a', 'mdl_a', 'gpt-x', 10, 1000000, 10)`); err != nil {
		t.Fatalf("sass_app insert usage_costs partition: %v", err)
	}
	var n int
	if err := tx.QueryRow(`SELECT count(*) FROM audit_events WHERE event_id = 'aev_app'`).Scan(&n); err != nil {
		t.Fatalf("sass_app select: %v", err)
	}
	if n != 1 {
		t.Fatalf("sass_app sees %d new rows, want 1", n)
	}
	if err := tx.QueryRow(`SELECT count(*) FROM usage_costs WHERE request_id = 'req_app'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("sass_app sees %d usage_costs rows (%v), want 1", n, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit sass_app insert: %v", err)
	}

	// ... but cannot UPDATE it (privilege denied, own transaction because an
	// error aborts the current transaction) ...
	var pgErr *pgconn.PgError
	tx2, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx2.Exec(`SET LOCAL ROLE sass_app`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx2.Exec(`UPDATE audit_events SET actor = 'usr_x' WHERE event_id = 'aev_app'`); !errors.As(err, &pgErr) || pgErr.Code != "42501" {
		t.Fatalf("sass_app UPDATE: err = %v, want permission denied (42501)", err)
	}
	_ = tx2.Rollback()

	// usage_costs partition is also append-only for sass_app and the trigger
	// was cloned onto the partition for the owner.
	tx3, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx3.Exec(`SET LOCAL ROLE sass_app`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx3.Exec(`UPDATE usage_costs SET pt_micro = 99 WHERE request_id = 'req_app'`); !errors.As(err, &pgErr) || pgErr.Code != "42501" {
		t.Fatalf("sass_app UPDATE usage_costs partition: err = %v, want permission denied (42501)", err)
	}
	_ = tx3.Rollback()

	// ... and the append-only trigger was cloned onto the partition for the owner.
	if _, err := db.Exec(`UPDATE audit_events SET actor = 'usr_x' WHERE event_id = 'aev_app'`); !errors.As(err, &pgErr) || pgErr.Code != "P0001" || !strings.Contains(pgErr.Message, "append-only") {
		t.Fatalf("owner UPDATE on new partition: err = %v, want P0001 append-only", err)
	}
	if _, err := db.Exec(`UPDATE usage_costs SET pt_micro = 99 WHERE request_id = 'req_app'`); !errors.As(err, &pgErr) || pgErr.Code != "P0001" || !strings.Contains(pgErr.Message, "append-only") {
		t.Fatalf("owner UPDATE on usage_costs partition: err = %v, want P0001 append-only", err)
	}
}

func TestEnsureUpcoming_CreatesCurrentAndNextMonthForEveryPartitionedTable(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	ctx := context.Background()

	now := time.Date(2031, 5, 20, 8, 0, 0, 0, time.UTC)
	created, err := partition.EnsureUpcoming(ctx, db, now)
	if err != nil {
		t.Fatalf("EnsureUpcoming: %v", err)
	}
	tables := []string{"usage_events", "call_records", "usage_aggregates", "usage_costs", "audit_events", "ops_audit_events"}
	want := len(tables) * 2
	if len(created) != want {
		t.Fatalf("EnsureUpcoming created %d partitions (%v), want %d", len(created), created, want)
	}
	for _, table := range tables {
		for _, suffix := range []string{"2031_05", "2031_06"} {
			if !hasPartition(t, db, table, table+"_"+suffix) {
				t.Errorf("partition %s_%s was not created", table, suffix)
			}
		}
	}

	// Re-running creates nothing.
	again, err := partition.EnsureUpcoming(ctx, db, now)
	if err != nil {
		t.Fatalf("second EnsureUpcoming: %v", err)
	}
	if len(again) != 0 {
		t.Fatalf("second EnsureUpcoming created %v, want none", again)
	}
}

func TestDropExpired_DropsOnlyExpiredPartitionsAndRecordsRanges(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	ctx := context.Background()

	now := time.Now().UTC()
	nowMonth := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	addMonths := func(t time.Time, n int) time.Time { return t.AddDate(0, n, 0) }

	// Expired: well beyond each retention (usage/audit 24 months, call_records 90 days).
	oldMonth := addMonths(nowMonth, -30)
	oldCallMonth := addMonths(nowMonth, -6)
	// Retained: current month (provisioned by the migration) and next month.
	for _, table := range []string{"usage_events", "usage_aggregates", "usage_costs", "audit_events", "ops_audit_events"} {
		if _, err := partition.EnsureMonth(ctx, db, table, oldMonth); err != nil {
			t.Fatalf("seed old %s: %v", table, err)
		}
	}
	if _, err := partition.EnsureMonth(ctx, db, "call_records", oldCallMonth); err != nil {
		t.Fatalf("seed old call_records: %v", err)
	}

	oldTime := oldMonth.AddDate(0, 0, 10)
	if _, err := db.Exec(`INSERT INTO usage_events
		(request_id, org_id, project_id, api_key_id, model_id, model_name,
		 input_tokens, output_tokens, cache_read_tokens, total_tokens, estimated, status, event_time)
		VALUES ('req_old', 'org_x', 'prj_x', 'key_x', 'mdl_1', 'gpt-x', 1, 1, 0, 2, false, 'success', $1)`, oldTime); err != nil {
		t.Fatalf("insert old usage_event: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO usage_costs
		(request_id, event_time, org_id, project_id, api_key_id, model_id, model_name,
		 list_cost_micro, multiplier_micro, pt_micro)
		VALUES ('req_old', $1, 'org_x', 'prj_x', 'key_x', 'mdl_1', 'gpt-x', 1, 1000000, 1)`, oldTime); err != nil {
		t.Fatalf("insert old usage_cost: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO audit_events (event_id, org_id, actor, action, target_type, target_id, created_at)
		VALUES ('aev_old', 'org_a', 'usr_1', 'org.renamed', 'org', 'org_a', $1)`, oldTime); err != nil {
		t.Fatalf("insert old audit_event: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO ops_audit_events (event_id, actor, action, target_type, target_id, created_at)
		VALUES ('oae_old', 'system', 'model.created', 'model', 'mdl_1', $1)`, oldTime); err != nil {
		t.Fatalf("insert old ops_audit_event: %v", err)
	}
	callOldTime := oldCallMonth.AddDate(0, 0, 10)
	if _, err := db.Exec(`INSERT INTO call_records
		(request_id, org_id, project_id, api_key_id, endpoint, stream, http_status, latency_ms, metered, recorded_at)
		VALUES ('req_call_old', 'org_x', 'prj_x', 'key_x', '/v1/chat/completions', false, 200, 10, true, $1)`, callOldTime); err != nil {
		t.Fatalf("insert old call_record: %v", err)
	}

	dropped, err := partition.DropExpired(ctx, db, now)
	if err != nil {
		t.Fatalf("DropExpired: %v", err)
	}

	// Every expired partition is dropped and reported with its range.
	wantDropped := map[string]struct {
		from, to time.Time
	}{
		"usage_events_" + oldMonth.Format("2006_01"):     {oldMonth, oldMonth.AddDate(0, 1, 0)},
		"usage_aggregates_" + oldMonth.Format("2006_01"): {oldMonth, oldMonth.AddDate(0, 1, 0)},
		"usage_costs_" + oldMonth.Format("2006_01"):      {oldMonth, oldMonth.AddDate(0, 1, 0)},
		"audit_events_" + oldMonth.Format("2006_01"):     {oldMonth, oldMonth.AddDate(0, 1, 0)},
		"ops_audit_events_" + oldMonth.Format("2006_01"): {oldMonth, oldMonth.AddDate(0, 1, 0)},
		"call_records_" + oldCallMonth.Format("2006_01"): {oldCallMonth, oldCallMonth.AddDate(0, 1, 0)},
	}
	if len(dropped) != len(wantDropped) {
		t.Fatalf("dropped %d partitions (%+v), want %d", len(dropped), dropped, len(wantDropped))
	}
	for _, d := range dropped {
		w, ok := wantDropped[d.Name]
		if !ok {
			t.Errorf("unexpected partition dropped: %+v", d)
			continue
		}
		if !d.From.Equal(w.from) || !d.To.Equal(w.to) {
			t.Errorf("%s range = [%s, %s), want [%s, %s)", d.Name, d.From, d.To, w.from, w.to)
		}
		if !strings.HasPrefix(d.Name, d.Table+"_") {
			t.Errorf("dropped record Table=%q does not match Partition=%q", d.Table, d.Name)
		}
	}

	// The expired rows are gone with their partitions.
	for _, q := range []string{
		`SELECT count(*) FROM usage_events WHERE request_id = 'req_old'`,
		`SELECT count(*) FROM usage_costs WHERE request_id = 'req_old'`,
		`SELECT count(*) FROM audit_events WHERE event_id = 'aev_old'`,
		`SELECT count(*) FROM ops_audit_events WHERE event_id = 'oae_old'`,
		`SELECT count(*) FROM call_records WHERE request_id = 'req_call_old'`,
	} {
		var n int
		if err := db.QueryRow(q).Scan(&n); err != nil {
			t.Fatalf("query after drop: %v", err)
		}
		if n != 0 {
			t.Errorf("expired row still visible after DROP (%s: %d)", q, n)
		}
	}

	// Current-month partitions are retained.
	for _, table := range []string{"usage_events", "call_records", "usage_aggregates", "usage_costs", "audit_events", "ops_audit_events"} {
		if !hasPartition(t, db, table, table+"_"+nowMonth.Format("2006_01")) {
			t.Errorf("current-month partition %s_%s was dropped", table, nowMonth.Format("2006_01"))
		}
	}

	// A second run is a no-op.
	again, err := partition.DropExpired(ctx, db, now)
	if err != nil {
		t.Fatalf("second DropExpired: %v", err)
	}
	if len(again) != 0 {
		t.Fatalf("second DropExpired dropped %v, want none", again)
	}
}

func TestMaintain_CreatesUpcomingAndDropsExpiredInOneRun(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	ctx := context.Background()

	// A far-future now avoids colliding with partitions provisioned by the
	// migration regardless of when the test runs.
	oldMonth := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := partition.EnsureMonth(ctx, db, "usage_events", oldMonth); err != nil {
		t.Fatalf("seed old usage_events: %v", err)
	}
	now := time.Date(2035, 5, 20, 8, 0, 0, 0, time.UTC)
	res, err := partition.Maintain(ctx, db, now)
	if err != nil {
		t.Fatalf("Maintain: %v", err)
	}
	if res.Skipped {
		t.Fatal("Maintain reported Skipped on an uncontended lock")
	}

	// Upcoming partitions for the month of now and the next month exist for
	// every managed table; the result reports those it created.
	for _, table := range partition.Tables() {
		for _, suffix := range []string{"2035_05", "2035_06"} {
			if !hasPartition(t, db, table, table+"_"+suffix) {
				t.Errorf("Maintain did not ensure %s_%s", table, suffix)
			}
		}
	}
	if len(res.Created) != len(partition.Tables())*2 {
		t.Errorf("Created = %v, want %d partitions", res.Created, len(partition.Tables())*2)
	}

	// The seeded old partition is dropped and reported.
	foundOld := false
	for _, d := range res.Dropped {
		if d.Name == "usage_events_2020_01" {
			foundOld = true
		}
	}
	if !foundOld {
		t.Errorf("Dropped = %+v, want usage_events_2020_01 among them", res.Dropped)
	}
}

func TestMaintain_SkipsWhenAnotherReplicaHoldsTheLock(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	ctx := context.Background()

	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock($1)`, partition.MaintenanceLockKey); err != nil {
		t.Fatalf("hold lock: %v", err)
	}
	defer func() {
		_, _ = conn.ExecContext(context.Background(), `SELECT pg_advisory_unlock($1)`, partition.MaintenanceLockKey)
	}()

	res, err := partition.Maintain(ctx, db, time.Date(2035, 5, 20, 8, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("Maintain: %v", err)
	}
	if !res.Skipped || len(res.Created) != 0 || len(res.Dropped) != 0 {
		t.Fatalf("Maintain while lock held = %+v, want Skipped with no changes", res)
	}
}

func TestMaintain_WarnsAboutPartitionsExpiringSoon(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	ctx := context.Background()

	// Pick a month far in the future and a now 3 days before its partition
	// ends: the partition ends within ExpiryWarningWindow (7 days).
	month := time.Date(2036, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := partition.EnsureMonth(ctx, db, "audit_events", month); err != nil {
		t.Fatalf("EnsureMonth: %v", err)
	}
	now := time.Date(2036, 1, 29, 0, 0, 0, 0, time.UTC) // 2036-02-01 - 3 days

	expiring, err := partition.ExpiringSoon(ctx, db, now)
	if err != nil {
		t.Fatalf("ExpiringSoon: %v", err)
	}
	found := false
	for _, p := range expiring {
		if p.Name == "audit_events_2036_01" {
			found = true
		}
	}
	if !found {
		t.Fatalf("ExpiringSoon = %+v, want audit_events_2036_01", expiring)
	}
}

func TestDropExpired_PrunesDedupRegistryKeys(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	ctx := context.Background()

	oldMonth := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := partition.EnsureMonth(ctx, db, "usage_events", oldMonth); err != nil {
		t.Fatalf("seed old usage_events: %v", err)
	}
	if _, err := partition.EnsureMonth(ctx, db, "call_records", oldMonth); err != nil {
		t.Fatalf("seed old call_records: %v", err)
	}
	oldAt := oldMonth.AddDate(0, 0, 10)
	if _, err := db.Exec(`INSERT INTO usage_event_keys (request_id, event_time) VALUES ('req_old_key', $1)`, oldAt); err != nil {
		t.Fatalf("insert usage_event_keys: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO call_record_keys (request_id, recorded_at) VALUES ('req_old_key', $1)`, oldAt); err != nil {
		t.Fatalf("insert call_record_keys: %v", err)
	}
	// A current-month key must survive the prune.
	now := time.Date(2035, 5, 20, 8, 0, 0, 0, time.UTC)
	if _, err := db.Exec(`INSERT INTO usage_event_keys (request_id, event_time) VALUES ('req_now_key', $1)`, now); err != nil {
		t.Fatalf("insert current usage_event_keys: %v", err)
	}

	if _, err := partition.DropExpired(ctx, db, now); err != nil {
		t.Fatalf("DropExpired: %v", err)
	}
	var oldKeys, nowKeys int
	if err := db.QueryRow(`SELECT count(*) FROM usage_event_keys WHERE request_id = 'req_old_key'`).Scan(&oldKeys); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT count(*) FROM usage_event_keys WHERE request_id = 'req_now_key'`).Scan(&nowKeys); err != nil {
		t.Fatal(err)
	}
	var callKeys int
	if err := db.QueryRow(`SELECT count(*) FROM call_record_keys WHERE request_id = 'req_old_key'`).Scan(&callKeys); err != nil {
		t.Fatal(err)
	}
	if oldKeys != 0 || callKeys != 0 {
		t.Errorf("expired dedup keys not pruned: usage_event_keys=%d call_record_keys=%d", oldKeys, callKeys)
	}
	if nowKeys != 1 {
		t.Errorf("current dedup key pruned: usage_event_keys=%d, want 1", nowKeys)
	}
}

// DropExpiredTables drops only the named tables' expired partitions and
// leaves other tables (notably audit_events / ops_audit_events) intact.
func TestDropExpiredTables_OnlyNamedTables(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	ctx := context.Background()
	old := time.Date(2022, 3, 15, 0, 0, 0, 0, time.UTC)
	for _, table := range []string{"usage_events", "call_records", "usage_aggregates", "audit_events", "ops_audit_events"} {
		if _, err := partition.EnsureMonth(ctx, db, table, old); err != nil {
			t.Fatalf("EnsureMonth(%s): %v", table, err)
		}
	}
	now := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	dropped, err := partition.DropExpiredTables(ctx, db, now, "usage_events", "call_records", "usage_aggregates")
	if err != nil {
		t.Fatalf("DropExpiredTables: %v", err)
	}
	if len(dropped) != 3 {
		t.Fatalf("dropped = %+v, want 3 usage tables", dropped)
	}
	if hasPartition(t, db, "usage_events", "usage_events_2022_03") || hasPartition(t, db, "call_records", "call_records_2022_03") ||
		hasPartition(t, db, "usage_aggregates", "usage_aggregates_2022_03") {
		t.Fatal("usage partitions not dropped")
	}
	// usage_costs is part of the usage retention table list.
	if _, err := partition.EnsureMonth(ctx, db, "usage_costs", old); err != nil {
		t.Fatal(err)
	}
	dropped, err = partition.DropExpiredTables(ctx, db, now, "usage_events", "call_records", "usage_aggregates", "usage_costs")
	if err != nil || len(dropped) != 1 || dropped[0].Name != "usage_costs_2022_03" {
		t.Fatalf("DropExpiredTables usage_costs = %+v (err %v), want usage_costs_2022_03", dropped, err)
	}
	// Audit partitions must be untouched.
	if !hasPartition(t, db, "audit_events", "audit_events_2022_03") || !hasPartition(t, db, "ops_audit_events", "ops_audit_events_2022_03") {
		t.Fatal("audit partitions were dropped by usage retention")
	}
	if _, err := partition.DropExpiredTables(ctx, db, now, "no_such_table"); err == nil {
		t.Fatal("unknown table accepted")
	}
}

// DropExpiredTables prunes the dedup registries of dropped metering
// partitions (matching the same retention).
func TestDropExpiredTables_PrunesDedupKeys(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	ctx := context.Background()
	old := time.Date(2022, 3, 15, 0, 0, 0, 0, time.UTC)
	if _, err := partition.EnsureMonth(ctx, db, "usage_events", old); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO usage_event_keys (request_id, event_time) VALUES ('req_old', $1), ('req_new', now())`, old); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	if _, err := partition.DropExpiredTables(ctx, db, now, "usage_events"); err != nil {
		t.Fatal(err)
	}
	var oldCount, newCount int
	_ = db.QueryRow(`SELECT count(*) FROM usage_event_keys WHERE request_id='req_old'`).Scan(&oldCount)
	_ = db.QueryRow(`SELECT count(*) FROM usage_event_keys WHERE request_id='req_new'`).Scan(&newCount)
	if oldCount != 0 || newCount != 1 {
		t.Fatalf("dedup keys old=%d new=%d, want 0/1", oldCount, newCount)
	}
}

// Review A13: the least-privilege application role (sass_app membership) has
// no DDL privileges; a CREATE/DROP refusal is detectable via
// IsPermissionDenied so callers can degrade gracefully.
func TestIsPermissionDenied_ForAppRoleDDL(t *testing.T) {
	t.Parallel()
	db, dsn := dbtest.TempDB(t)
	ctx := context.Background()
	appDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = appDB.Close() })
	appDB.SetMaxOpenConns(1)
	if _, err := appDB.ExecContext(ctx, `SET ROLE sass_app`); err != nil {
		t.Fatalf("SET ROLE sass_app: %v", err)
	}
	if _, err := partition.EnsureMonth(ctx, appDB, "usage_events", time.Date(2033, 1, 15, 0, 0, 0, 0, time.UTC)); err == nil {
		t.Fatal("EnsureMonth as sass_app succeeded, want permission denied")
	} else if !partition.IsPermissionDenied(err) {
		t.Fatalf("EnsureMonth as sass_app err = %v, want IsPermissionDenied", err)
	}
	// The owner role succeeds and the error helper ignores unrelated errors.
	if _, err := partition.EnsureMonth(ctx, db, "usage_events", time.Date(2033, 1, 15, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatalf("EnsureMonth as owner: %v", err)
	}
	if partition.IsPermissionDenied(errors.New("boom")) {
		t.Error("IsPermissionDenied(errors.New) = true")
	}
}
