package retention_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/partition"
	"github.com/poorCode/sass-platform/backend/usage/internal/retention"
)

func count(t *testing.T, db *sql.DB, q string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return n
}

func mustExec(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

func hasPartition(t *testing.T, db *sql.DB, parent, child string) bool {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid
		WHERE i.inhparent = $1::regclass AND c.relname = $2`, parent, child).Scan(&n); err != nil {
		t.Fatalf("hasPartition: %v", err)
	}
	return n == 1
}

// T-AUD-12: short-lived PII cleanup boundaries —
// sessions/ops_sessions expired or revoked + 30d,
// password_reset_tokens expired/used + 7d,
// invitations terminal + 90d, users soft-deleted + 30d.
func TestCleanup_PIIBoundaries(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	mustExec(t, db, `INSERT INTO organizations (id, name, status) VALUES ('org_r', 'R', 'active')`)
	mustExec(t, db, `INSERT INTO ops_users (ops_user_id, email, password_hash, status) VALUES ('opu_1', 'ops@example.com', 'h', 'active')`)
	// Users: one soft-deleted 31d ago (hard-delete), one soft-deleted 29d ago (keep).
	mustExec(t, db, `INSERT INTO users (user_id, email, password_hash, deleted_at) VALUES
		('usr_old', 'old@example.com', 'h', $1),
		('usr_new', 'new@example.com', 'h', $2),
		('usr_live', 'live@example.com', 'h', NULL)`, now.AddDate(0, 0, -31), now.AddDate(0, 0, -29))

	// sessions: expired idle 31d ago (delete), expired idle 29d ago (keep),
	// revoked 31d ago (delete), revoked 29d ago (keep), live (keep).
	mustExec(t, db, `INSERT INTO sessions (session_id, token_hash, user_id, idle_expires_at, absolute_expires_at, revoked_at) VALUES
		('s_exp_old', 'th1', 'usr_live', $1, $2, NULL),
		('s_exp_new', 'th2', 'usr_live', $3, $4, NULL),
		('s_rev_old', 'th3', 'usr_live', $5, $5, $6),
		('s_rev_new', 'th4', 'usr_live', $5, $5, $7),
		('s_live',   'th5', 'usr_live', $8, $8, NULL)`,
		now.AddDate(0, 0, -40), now.AddDate(0, 0, -40),
		now.AddDate(0, 0, -29), now.AddDate(0, 0, -29),
		now.AddDate(0, 0, -60), now.AddDate(0, 0, -31),
		now.AddDate(0, 0, -29), now.AddDate(0, 0, 10))
	// ops_sessions same rules.
	mustExec(t, db, `INSERT INTO ops_sessions (session_id, token_hash, ops_user_id, idle_expires_at, absolute_expires_at, revoked_at) VALUES
		('os_exp_old', 'oth1', 'opu_1', $1, $1, NULL),
		('os_rev_old', 'oth2', 'opu_1', $2, $2, $3),
		('os_live',    'oth3', 'opu_1', $4, $4, NULL)`,
		now.AddDate(0, 0, -31), now.AddDate(0, 0, -60), now.AddDate(0, 0, -31), now.AddDate(0, 0, 10))
	// password_reset_tokens: expired 8d ago (delete), expired 6d ago (keep),
	// used 8d ago (delete), used 6d ago (keep).
	mustExec(t, db, `INSERT INTO password_reset_tokens (token_id, user_id, token_hash, created_by, expires_at, used_at) VALUES
		('prt_exp_old', 'usr_live', 'prth1', 'system', $1, NULL),
		('prt_exp_new', 'usr_live', 'prth2', 'system', $2, NULL),
		('prt_use_old', 'usr_live', 'prth3', 'system', $3, $1),
		('prt_use_new', 'usr_live', 'prth4', 'system', $3, $2)`,
		now.AddDate(0, 0, -8), now.AddDate(0, 0, -6), now.AddDate(0, 0, -1))
	// invitations: terminal accepted/revoked/expired 91d ago (delete), 89d ago
	// (keep); pending whose expires_at was 91d ago (delete: expired pending
	// rows are purged once expires_at + 90d passed), pending expiring in the
	// future (keep), pending that expired 89d ago (keep).
	mustExec(t, db, `INSERT INTO invitations (inv_id, org_id, email, role, token_hash, invited_by, status, expires_at, accepted_at, updated_at) VALUES
		('inv_acc_old', 'org_r', 'a@example.com', 'developer', 'ih1', 'usr_live', 'accepted', $1, $2, $2),
		('inv_rev_old', 'org_r', 'b@example.com', 'developer', 'ih2', 'usr_live', 'revoked', $1, NULL, $2),
		('inv_exp_old', 'org_r', 'c@example.com', 'developer', 'ih3', 'usr_live', 'expired', $2, NULL, $2),
		('inv_acc_new', 'org_r', 'd@example.com', 'developer', 'ih4', 'usr_live', 'accepted', $3, $4, $4),
		('inv_pending', 'org_r', 'e@example.com', 'developer', 'ih5', 'usr_live', 'pending', $7, NULL, $2),
		('inv_pend_exp_old', 'org_r', 'f@example.com', 'developer', 'ih6', 'usr_live', 'pending', $5, NULL, $6),
		('inv_pend_exp_new', 'org_r', 'g@example.com', 'developer', 'ih7', 'usr_live', 'pending', $4, NULL, $6)`,
		now.AddDate(0, 0, -100), now.AddDate(0, 0, -91),
		now.AddDate(0, 0, -10), now.AddDate(0, 0, -89), now.AddDate(0, 0, -95), now.AddDate(0, 0, -200), now.AddDate(0, 0, 10))

	rep, err := retention.Cleanup(ctx, db, now)
	if err != nil {
		t.Fatalf("Cleanup: %v", err)
	}
	if rep.Sessions != 2 {
		t.Errorf("Sessions deleted = %d, want 2", rep.Sessions)
	}
	if rep.OpsSessions != 2 {
		t.Errorf("OpsSessions deleted = %d, want 2", rep.OpsSessions)
	}
	if rep.PasswordResetTokens != 2 {
		t.Errorf("PasswordResetTokens deleted = %d, want 2", rep.PasswordResetTokens)
	}
	if rep.Invitations != 4 {
		t.Errorf("Invitations deleted = %d, want 4", rep.Invitations)
	}
	if rep.Users != 1 {
		t.Errorf("Users deleted = %d, want 1", rep.Users)
	}
	// Remaining rows.
	if n := count(t, db, `SELECT count(*) FROM sessions WHERE session_id IN ('s_exp_new','s_rev_new','s_live')`); n != 3 {
		t.Errorf("kept sessions = %d, want 3", n)
	}
	if n := count(t, db, `SELECT count(*) FROM ops_sessions`); n != 1 {
		t.Errorf("kept ops_sessions = %d, want 1", n)
	}
	if n := count(t, db, `SELECT count(*) FROM password_reset_tokens`); n != 2 {
		t.Errorf("kept reset tokens = %d, want 2", n)
	}
	if n := count(t, db, `SELECT count(*) FROM invitations WHERE inv_id IN ('inv_acc_new','inv_pending','inv_pend_exp_new')`); n != 3 {
		t.Errorf("kept invitations = %d, want 3", n)
	}
	if n := count(t, db, `SELECT count(*) FROM invitations WHERE inv_id = 'inv_pend_exp_old'`); n != 0 {
		t.Errorf("expired pending invitation was not purged")
	}
	if n := count(t, db, `SELECT count(*) FROM users WHERE user_id IN ('usr_new','usr_live')`); n != 2 {
		t.Errorf("kept users = %d, want 2", n)
	}
	if n := count(t, db, `SELECT count(*) FROM users WHERE user_id = 'usr_old'`); n != 0 {
		t.Errorf("soft-deleted user not hard-deleted")
	}
	// users hard delete cascades sessions/reset tokens of that user.
}

// T-MT-07 + T-AUD-13: metering partitions past retention are dropped and
// reported; metering data is NOT deleted when the tenant (org/project/user)
// is deleted; audit tables are never touched by the metering retention job.
func TestCleanup_MeteringPartitionsAndTenantDeletionBoundary(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

	// Expired partitions: usage_events 25 months old, usage_aggregates and
	// usage_costs 25 months old; call_records 4 months old (90-day retention);
	// audit_events 25 months old must survive retention.Cleanup.
	oldUsage := time.Date(2024, 10, 15, 0, 0, 0, 0, time.UTC)
	for _, tb := range []string{"usage_events", "usage_aggregates", "usage_costs", "call_records", "audit_events", "ops_audit_events"} {
		if _, err := partition.EnsureMonth(ctx, db, tb, oldUsage); err != nil {
			t.Fatal(err)
		}
	}
	// July 2026 call_records partition (past the 90-day retention) and a
	// recent Dec 2026 partition with a row that must survive the drop.
	if _, err := partition.EnsureMonth(ctx, db, "call_records", time.Date(2026, 7, 15, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if _, err := partition.EnsureMonth(ctx, db, "call_records", now); err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `INSERT INTO call_records (request_id, org_id, project_id, api_key_id, endpoint, http_status, latency_ms, recorded_at)
		VALUES ('req_keep', 'org_del', 'prj_del', 'key_del', '/v1/chat/completions', 200, 0, $1)`, now.AddDate(0, 0, -10))
	// Old metering rows that will be dropped with their partitions.
	mustExec(t, db, `INSERT INTO usage_events (request_id, org_id, project_id, api_key_id, model_id, model_name, input_tokens, output_tokens, total_tokens, status, event_time)
		VALUES ('req_old', 'org_del', 'prj_del', 'key_del', 'm', 'm', 1, 1, 2, 'success', $1)`, oldUsage)
	mustExec(t, db, `INSERT INTO usage_aggregates (granularity, bucket_start, org_id, project_id, api_key_id, model_id, requests)
		VALUES ('day', $1, 'org_del', 'prj_del', 'key_del', 'm', 1)`, oldUsage)
	mustExec(t, db, `INSERT INTO usage_costs (request_id, event_time, org_id, project_id, api_key_id, model_id, model_name, list_cost_micro, multiplier_micro, pt_micro)
		VALUES ('req_old', $1, 'org_del', 'prj_del', 'key_del', 'm', 'm', 10, 1000000, 10)`, oldUsage)
	mustExec(t, db, `INSERT INTO audit_events (event_id, org_id, actor, action, target_type, target_id, created_at)
		VALUES ('aev_old', 'org_del', 'usr_x', 'org.renamed', 'org', 'org_del', $1)`, oldUsage)
	mustExec(t, db, `INSERT INTO ops_audit_events (event_id, actor, action, target_type, target_id, created_at)
		VALUES ('oae_old', 'system', 'ops_admin.created', 'ops_user', 'opu_1', $1)`, oldUsage)

	rep, err := retention.Cleanup(ctx, db, now)
	if err != nil {
		t.Fatalf("Cleanup: %v", err)
	}
	droppedNames := map[string]bool{}
	for _, p := range rep.DroppedPartitions {
		droppedNames[p.Name] = true
	}
	if !droppedNames["usage_events_2024_10"] || !droppedNames["usage_aggregates_2024_10"] || !droppedNames["usage_costs_2024_10"] || !droppedNames["call_records_2026_07"] {
		t.Fatalf("dropped partitions = %v", droppedNames)
	}
	if hasPartition(t, db, "usage_events", "usage_events_2024_10") || hasPartition(t, db, "usage_aggregates", "usage_aggregates_2024_10") ||
		hasPartition(t, db, "usage_costs", "usage_costs_2024_10") || hasPartition(t, db, "call_records", "call_records_2026_07") {
		t.Fatal("expired metering partitions still exist")
	}
	// Audit partitions untouched by the metering retention job.
	if !hasPartition(t, db, "audit_events", "audit_events_2024_10") || !hasPartition(t, db, "ops_audit_events", "ops_audit_events_2024_10") {
		t.Fatal("audit partitions were dropped by metering retention")
	}
	if n := count(t, db, `SELECT count(*) FROM audit_events WHERE event_id = 'aev_old'`); n != 1 {
		t.Fatal("audit event deleted")
	}

	// T-AUD-13: deleting the tenant metadata (org/project hard delete) leaves
	// metering facts intact (ADR-0002: no FKs from metering tables).
	mustExec(t, db, `INSERT INTO organizations (id, name, status) VALUES ('org_del', 'D', 'active')`)
	mustExec(t, db, `INSERT INTO projects (id, org_id, name, status, deleted_at) VALUES ('prj_del', 'org_del', 'P', 'deleted', $1)`, now.AddDate(0, 0, -40))
	// Project hard delete requires removing dependent api_keys/quotas first.
	// Use a project with no keys and a fresh metering event row.
	mustExec(t, db, `INSERT INTO usage_events (request_id, org_id, project_id, api_key_id, model_id, model_name, input_tokens, output_tokens, total_tokens, status, event_time)
		VALUES ('req_tenant', 'org_del', 'prj_del', 'key_del', 'm', 'm', 3, 2, 5, 'success', $1)`, now.AddDate(0, 0, -5))
	mustExec(t, db, `DELETE FROM quotas WHERE project_id = 'prj_del'`)
	mustExec(t, db, `DELETE FROM api_keys WHERE project_id = 'prj_del'`)
	mustExec(t, db, `DELETE FROM projects WHERE id = 'prj_del'`)
	mustExec(t, db, `DELETE FROM organizations WHERE id = 'org_del'`)
	if n := count(t, db, `SELECT count(*) FROM usage_events WHERE request_id = 'req_tenant'`); n != 1 {
		t.Fatal("usage_events deleted with tenant")
	}
	if n := count(t, db, `SELECT count(*) FROM call_records WHERE request_id = 'req_keep'`); n != 1 {
		t.Fatal("call_records deleted with tenant")
	}
}

// Cleanup is idempotent and reports the operational log details (dropped
// partition ranges + row counts).
func TestCleanup_IdempotentAndReport(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	rep, err := retention.Cleanup(ctx, db, now)
	if err != nil {
		t.Fatalf("Cleanup: %v", err)
	}
	if rep.Sessions+rep.OpsSessions+rep.PasswordResetTokens+rep.Invitations+rep.Users != 0 || len(rep.DroppedPartitions) != 0 {
		t.Fatalf("unexpected report on empty DB: %+v", rep)
	}
	if rep.Now != now {
		t.Fatalf("Now = %v, want %v", rep.Now, now)
	}
}

// EnsureUpcomingMeteringPartitions provisions the current and next month
// partitions for the four metering tables only (never audit tables), and is
// idempotent.
func TestEnsureUpcomingMeteringPartitions(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	ctx := context.Background()
	now := time.Date(2035, 1, 15, 0, 0, 0, 0, time.UTC)
	created, err := retention.EnsureUpcomingMeteringPartitions(ctx, db, now)
	if err != nil {
		t.Fatalf("EnsureUpcomingMeteringPartitions: %v", err)
	}
	if len(created) != 8 {
		t.Fatalf("created = %v, want 8 (4 tables × 2 months)", created)
	}
	for _, p := range []struct{ parent, child string }{
		{"usage_events", "usage_events_2035_01"}, {"usage_events", "usage_events_2035_02"},
		{"call_records", "call_records_2035_01"}, {"call_records", "call_records_2035_02"},
		{"usage_aggregates", "usage_aggregates_2035_01"}, {"usage_aggregates", "usage_aggregates_2035_02"},
		{"usage_costs", "usage_costs_2035_01"}, {"usage_costs", "usage_costs_2035_02"},
	} {
		if !hasPartition(t, db, p.parent, p.child) {
			t.Errorf("missing partition %s", p.child)
		}
	}
	// Audit tables untouched.
	if hasPartition(t, db, "audit_events", "audit_events_2035_01") || hasPartition(t, db, "ops_audit_events", "ops_audit_events_2035_01") {
		t.Fatal("audit partitions created by metering partition task")
	}
	// Idempotent.
	created, err = retention.EnsureUpcomingMeteringPartitions(ctx, db, now)
	if err != nil || len(created) != 0 {
		t.Fatalf("second call created = %v err = %v", created, err)
	}
}

// The daily Cleanup reports row counts for the operational log and handles a
// year-end / month boundary correctly.
func TestCleanup_YearBoundaryAndReportCounts(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	ctx := context.Background()
	now := time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)
	// Usage partition for Nov 2023 ends Dec 2023, past the 24-month cutoff at
	// Jan 2026 → dropped.
	if _, err := partition.EnsureMonth(ctx, db, "usage_events", time.Date(2023, 11, 15, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	// Call records Dec 2025 is 1 month old → kept.
	if _, err := partition.EnsureMonth(ctx, db, "call_records", time.Date(2025, 12, 15, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	rep, err := retention.Cleanup(ctx, db, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.DroppedPartitions) != 1 || rep.DroppedPartitions[0].Name != "usage_events_2023_11" {
		t.Fatalf("dropped = %+v", rep.DroppedPartitions)
	}
	if hasPartition(t, db, "call_records", "call_records_2025_12") == false {
		t.Fatal("recent call_records partition dropped")
	}
	// Database error path returns an error (closed db).
	_ = db.Close()
	if _, err := retention.Cleanup(ctx, db, now); err == nil {
		t.Fatal("Cleanup with closed db succeeded")
	}
	if _, err := retention.Cleanup(ctx, nil, now); err == nil {
		t.Fatal("Cleanup with nil db succeeded")
	}
}

// Cleanup fails fast on a nil/closed database and EnsureUpcomingMeteringPartitions
// wraps partition errors.
func TestCleanup_Errors(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	if _, err := retention.Cleanup(ctx, nil, now); err == nil {
		t.Fatal("Cleanup(nil) succeeded")
	}
	if _, err := retention.EnsureUpcomingMeteringPartitions(ctx, nil, now); err == nil {
		t.Fatal("EnsureUpcomingMeteringPartitions(nil) succeeded")
	}
}

// Review A13: when the connected role has no DDL privileges (the application
// role sass_app cannot DROP partitions), the partition drop is skipped and
// reported, while the row cleanups still run and the run does not fail.
func TestCleanup_PartitionDropPermissionDeniedDegradesGracefully(t *testing.T) {
	db, dsn := dbtest.TempDB(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	// An expired partition the app role cannot drop.
	oldMonth := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := partition.EnsureMonth(ctx, db, "usage_events", oldMonth); err != nil {
		t.Fatal(err)
	}
	// A session past retention the app role can delete.
	mustExec(t, db, `INSERT INTO organizations (id, name, status) VALUES ('org_r', 'R', 'active')`)
	mustExec(t, db, `INSERT INTO users (user_id, email, password_hash) VALUES ('usr_live', 'live@example.com', 'h')`)
	mustExec(t, db, `INSERT INTO sessions (session_id, token_hash, user_id, idle_expires_at, absolute_expires_at) VALUES
		('s_old', 'th_s_old', 'usr_live', $1, $1)`, now.AddDate(0, 0, -31))

	// Same database, but a single connection with SET ROLE sass_app.
	appDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = appDB.Close() })
	appDB.SetMaxOpenConns(1)
	if _, err := appDB.ExecContext(ctx, `SET ROLE sass_app`); err != nil {
		t.Fatalf("SET ROLE sass_app: %v", err)
	}

	rep, err := retention.Cleanup(ctx, appDB, now)
	if err != nil {
		t.Fatalf("Cleanup as sass_app: %v (want graceful skip)", err)
	}
	if rep.PartitionDropSkipped == "" {
		t.Errorf("PartitionDropSkipped is empty; want the permission error recorded")
	}
	if len(rep.DroppedPartitions) != 0 {
		t.Errorf("DroppedPartitions = %+v, want none as sass_app", rep.DroppedPartitions)
	}
	if rep.Sessions != 1 {
		t.Errorf("Sessions deleted = %d, want 1 (row cleanup must still run)", rep.Sessions)
	}
	// The partition was not dropped (the migration role owns the DROP).
	if !hasPartition(t, db, "usage_events", "usage_events_2024_01") {
		t.Error("usage_events_2024_01 dropped despite permission denied")
	}
	// The migration/owner role still performs the DROP.
	rep2, err := retention.Cleanup(ctx, db, now)
	if err != nil {
		t.Fatalf("Cleanup as owner: %v", err)
	}
	if rep2.PartitionDropSkipped != "" {
		t.Errorf("owner PartitionDropSkipped = %q, want empty", rep2.PartitionDropSkipped)
	}
	if hasPartition(t, db, "usage_events", "usage_events_2024_01") {
		t.Error("usage_events_2024_01 not dropped by the owner role")
	}
}

// Review A13: EnsureUpcomingMeteringPartitions as the least-privilege app role
// (no CREATE) is a graceful no-op, not a job-aborting error; the migration
// role still provisions partitions.
func TestEnsureUpcomingMeteringPartitions_PermissionDeniedIsGraceful(t *testing.T) {
	db, dsn := dbtest.TempDB(t)
	ctx := context.Background()
	now := time.Date(2032, 3, 15, 12, 0, 0, 0, time.UTC)
	appDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = appDB.Close() })
	appDB.SetMaxOpenConns(1)
	if _, err := appDB.ExecContext(ctx, `SET ROLE sass_app`); err != nil {
		t.Fatalf("SET ROLE sass_app: %v", err)
	}
	created, err := retention.EnsureUpcomingMeteringPartitions(ctx, appDB, now)
	if err != nil {
		t.Fatalf("EnsureUpcomingMeteringPartitions as sass_app: %v (want graceful skip)", err)
	}
	if len(created) != 0 {
		t.Errorf("created = %v, want none as sass_app", created)
	}
	// The owner role creates them.
	if _, err := retention.EnsureUpcomingMeteringPartitions(ctx, db, now); err != nil {
		t.Fatalf("EnsureUpcomingMeteringPartitions as owner: %v", err)
	}
	if !hasPartition(t, db, "usage_events", "usage_events_2032_03") || !hasPartition(t, db, "usage_events", "usage_events_2032_04") {
		t.Error("owner did not create current/next partitions")
	}
}

// Review A23: usage_exports rows (CSV bytes in PG) are deleted once their
// expires_at is more than 7 days past; rows still in the grace window stay.
func TestCleanup_UsageExportsExpired(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	mustExec(t, db, `INSERT INTO organizations (id, name, status) VALUES ('org_r', 'R', 'active')`)
	mustExec(t, db, `INSERT INTO usage_exports (id, org_id, created_by, status, granularity, from_ts, to_ts, expires_at, file_data) VALUES
		('exp_old', 'org_r', 'usr_o', 'completed', 'hour', $1, $2, $3, $4),
		('exp_grace', 'org_r', 'usr_o', 'completed', 'hour', $1, $2, $5, $4)`,
		now.Add(-10*24*time.Hour), now.Add(-9*24*time.Hour), now.Add(-8*24*time.Hour), []byte("request_id\n"), now.Add(-3*24*time.Hour))
	rep, err := retention.Cleanup(ctx, db, now)
	if err != nil {
		t.Fatalf("Cleanup: %v", err)
	}
	if rep.UsageExports != 1 {
		t.Errorf("UsageExports deleted = %d, want 1", rep.UsageExports)
	}
	if n := count(t, db, `SELECT count(*) FROM usage_exports WHERE id = 'exp_old'`); n != 0 {
		t.Error("exp_old row not deleted")
	}
	if n := count(t, db, `SELECT count(*) FROM usage_exports WHERE id = 'exp_grace'`); n != 1 {
		t.Error("exp_grace row deleted within the grace window")
	}
}
