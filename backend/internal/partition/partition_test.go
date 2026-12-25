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
	for _, table := range []string{"audit_events", "ops_audit_events", "usage_events", "call_records"} {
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
	var n int
	if err := tx.QueryRow(`SELECT count(*) FROM audit_events WHERE event_id = 'aev_app'`).Scan(&n); err != nil {
		t.Fatalf("sass_app select: %v", err)
	}
	if n != 1 {
		t.Fatalf("sass_app sees %d new rows, want 1", n)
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

	// ... and the append-only trigger was cloned onto the partition for the owner.
	if _, err := db.Exec(`UPDATE audit_events SET actor = 'usr_x' WHERE event_id = 'aev_app'`); !errors.As(err, &pgErr) || pgErr.Code != "P0001" || !strings.Contains(pgErr.Message, "append-only") {
		t.Fatalf("owner UPDATE on new partition: err = %v, want P0001 append-only", err)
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
	tables := []string{"usage_events", "call_records", "usage_aggregates", "audit_events", "ops_audit_events"}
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
	for _, table := range []string{"usage_events", "usage_aggregates", "audit_events", "ops_audit_events"} {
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
		"audit_events_" + oldMonth.Format("2006_01"):     {oldMonth, oldMonth.AddDate(0, 1, 0)},
		"ops_audit_events_" + oldMonth.Format("2006_01"): {oldMonth, oldMonth.AddDate(0, 1, 0)},
		"call_records_" + oldCallMonth.Format("2006_01"): {oldCallMonth, oldCallMonth.AddDate(0, 1, 0)},
	}
	if len(dropped) != len(wantDropped) {
		t.Fatalf("dropped %d partitions (%+v), want %d", len(dropped), dropped, len(wantDropped))
	}
	for _, d := range dropped {
		w, ok := wantDropped[d.Partition]
		if !ok {
			t.Errorf("unexpected partition dropped: %+v", d)
			continue
		}
		if !d.From.Equal(w.from) || !d.To.Equal(w.to) {
			t.Errorf("%s range = [%s, %s), want [%s, %s)", d.Partition, d.From, d.To, w.from, w.to)
		}
		if !strings.HasPrefix(d.Partition, d.Table+"_") {
			t.Errorf("dropped record Table=%q does not match Partition=%q", d.Table, d.Partition)
		}
	}

	// The expired rows are gone with their partitions.
	for _, q := range []string{
		`SELECT count(*) FROM usage_events WHERE request_id = 'req_old'`,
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
	for _, table := range []string{"usage_events", "call_records", "usage_aggregates", "audit_events", "ops_audit_events"} {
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

	oldMonth := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := partition.EnsureMonth(ctx, db, "usage_events", oldMonth); err != nil {
		t.Fatalf("seed old usage_events: %v", err)
	}
	// now is close to the migration-provisioned months so only the seeded
	// 2020 partition is beyond retention.
	now := time.Date(2027, 2, 15, 8, 0, 0, 0, time.UTC)
	res, err := partition.Maintain(ctx, db, now)
	if err != nil {
		t.Fatalf("Maintain: %v", err)
	}
	if len(res.Created) != len(partition.Tables())*2 {
		t.Errorf("Created = %v, want %d partitions", res.Created, len(partition.Tables())*2)
	}
	if len(res.Dropped) != 1 || res.Dropped[0].Partition != "usage_events_2020_01" {
		t.Errorf("Dropped = %+v, want usage_events_2020_01", res.Dropped)
	}
}
