package ratelimit_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/partition"
	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
)

func insertUsageEvent(t *testing.T, db *sql.DB, projectID, modelID string, totalTokens int64, estimated bool, eventTime time.Time, requestID string) {
	t.Helper()
	if requestID == "" {
		requestID = ids.Real("req_")
	}
	_, err := db.Exec(`
		INSERT INTO usage_events (request_id, org_id, project_id, api_key_id, model_id, model_name,
			input_tokens, output_tokens, cache_read_tokens, total_tokens, estimated, status, event_time)
		VALUES ($1, 'org_usage', $2, 'key_usage', $3, 'm', $4, 0, 0, $5, $6, 'success', $7)`,
		requestID, projectID, modelID, totalTokens, totalTokens, estimated, eventTime,
	)
	if err != nil {
		t.Fatalf("insert usage event: %v", err)
	}
}

// T-QL-09: monthly-quota reconciliation recomputes the current UTC month's
// total_tokens from usage_events (including estimated events), fixes the Redis
// quota:month:<pid>:<yyyymm> counter, and reports the diff for alerting.
func TestReconcileMonthlyQuota_FixesRedisFromUsageEvents(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	rds := sharedRDS(t)
	ctx := context.Background()

	// Today (UTC) is inside a provisioned partition (migrations create the
	// current + next month). Use a fixed Clock for the reconciliation date so
	// the test is deterministic while events are inserted at now().
	now := time.Now().UTC()
	mKey := func(pid string) string { return ratelimit.MonthlyQuotaKey(pid, now) }

	pid := "prj_reconcile_" + newProjectID(t)
	cleanupProject(t, rds, pid)

	// Current month events: 100 + 250 (estimated) + 50 = 400.
	insertUsageEvent(t, db, pid, "mdl_1", 100, false, now, "")
	insertUsageEvent(t, db, pid, "mdl_2", 250, true, now, "")
	insertUsageEvent(t, db, pid, "mdl_1", 50, false, now, "")
	// Previous month event must not be counted in the current month.
	prev := monthStart(now).AddDate(0, -1, 0).Add(time.Hour)
	if _, err := partition.EnsureMonth(ctx, db, "usage_events", prev); err != nil {
		t.Fatalf("EnsureMonth prev: %v", err)
	}
	insertUsageEvent(t, db, pid, "mdl_1", 999, false, prev, "")
	// Another project's events must not leak into this project's counter.
	otherPID := "prj_reconcile_other_" + newProjectID(t)
	cleanupProject(t, rds, otherPID)
	insertUsageEvent(t, db, otherPID, "mdl_1", 777, false, now, "")

	// Redis has drifted (e.g. Redis restart/loss or release failures).
	if _, err := rds.DoCtx(ctx, "SET", mKey(pid), "9999"); err != nil {
		t.Fatal(err)
	}

	report, err := ratelimit.ReconcileMonthlyQuota(ctx, db, rds, ratelimit.ReconcileOptions{Now: now, ProjectIDs: []string{pid, otherPID}})
	if err != nil {
		t.Fatalf("ReconcileMonthlyQuota: %v", err)
	}
	if report.Month != now.Format("200601") {
		t.Errorf("Month = %q, want %s", report.Month, now.Format("200601"))
	}
	if report.ProjectsChecked < 1 {
		t.Errorf("ProjectsChecked = %d, want >= 1", report.ProjectsChecked)
	}
	var pidResult *ratelimit.ProjectReconcile
	for i := range report.Projects {
		if report.Projects[i].ProjectID == pid {
			pidResult = &report.Projects[i]
		}
	}
	if pidResult == nil {
		t.Fatalf("report has no entry for project %s: %+v", pid, report.Projects)
	}
	if pidResult.UsageEventsTokens != 400 {
		t.Errorf("UsageEventsTokens = %d, want 400", pidResult.UsageEventsTokens)
	}
	if pidResult.RedisBefore != 9999 {
		t.Errorf("RedisBefore = %d, want 9999", pidResult.RedisBefore)
	}
	if pidResult.Diff != 9999-400 {
		t.Errorf("Diff = %d, want %d", pidResult.Diff, 9999-400)
	}
	// Review A6: Ratio is the alerting unit |diff| / usage_events tokens.
	if want := float64(9999-400) / 400; pidResult.Ratio != want {
		t.Errorf("Ratio = %v, want %v", pidResult.Ratio, want)
	}
	if pidResult.Fixed != true {
		t.Errorf("Fixed = %v, want true", pidResult.Fixed)
	}
	if got := redisInt(t, rds, mKey(pid)); got != 400 {
		t.Errorf("redis monthly counter = %d after reconcile, want 400", got)
	}
	// TTL is end of month + 7 days.
	expiry := ratelimit.QuotaMonthExpiry(now)
	wantTTL := int64(time.Until(expiry).Milliseconds())
	if ttl := redisPttlMs(t, rds, mKey(pid)); ttl < wantTTL-5000 || ttl > wantTTL+5000 {
		t.Errorf("reconciled key PTTL = %dms, want ~%dms", ttl, wantTTL)
	}
	// The other project was also reconciled to its own 777.
	if got := redisInt(t, rds, mKey(otherPID)); got != 777 {
		t.Errorf("other project redis counter = %d, want 777", got)
	}

	// Second run: no diff, no fix.
	report2, err := ratelimit.ReconcileMonthlyQuota(ctx, db, rds, ratelimit.ReconcileOptions{Now: now, ProjectIDs: []string{pid, otherPID}})
	if err != nil {
		t.Fatal(err)
	}
	if report2.DiffCount != 0 {
		t.Errorf("second run DiffCount = %d, want 0", report2.DiffCount)
	}
	if report2.FixedCount != 0 {
		t.Errorf("second run FixedCount = %d, want 0", report2.FixedCount)
	}
	if report2.ProjectsChecked != 2 {
		t.Errorf("second run ProjectsChecked = %d, want 2", report2.ProjectsChecked)
	}
}

func TestReconcileMonthlyQuota_MissingRedisKeyCountsAsZeroAndReportsOnlyDifferences(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	rds := sharedRDS(t)
	ctx := context.Background()

	now := time.Now().UTC()
	pid := "prj_reconcile_missing_" + newProjectID(t)
	cleanupProject(t, rds, pid)
	insertUsageEvent(t, db, pid, "mdl_1", 123, false, now, "")

	report, err := ratelimit.ReconcileMonthlyQuota(ctx, db, rds, ratelimit.ReconcileOptions{Now: now, ProjectIDs: []string{pid}})
	if err != nil {
		t.Fatalf("ReconcileMonthlyQuota: %v", err)
	}
	var found *ratelimit.ProjectReconcile
	for i := range report.Projects {
		if report.Projects[i].ProjectID == pid {
			found = &report.Projects[i]
		}
	}
	if found == nil {
		t.Fatalf("missing project entry for %s", pid)
	}
	if found.RedisBefore != 0 || found.UsageEventsTokens != 123 || found.Diff != -123 || !found.Fixed {
		t.Errorf("entry = %+v, want RedisBefore 0 / usage 123 / diff -123 / fixed", found)
	}
	// Under-counts alert too: Ratio is positive (absolute diff / usage tokens).
	if want := 123.0 / 123.0; found.Ratio != want {
		t.Errorf("Ratio = %v, want %v (absolute ratio)", found.Ratio, want)
	}
	if got := redisInt(t, rds, ratelimit.MonthlyQuotaKey(pid, now)); got != 123 {
		t.Errorf("redis counter = %d, want 123", got)
	}
	// Every reported difference is in the alert list.
	if report.DiffCount < 1 || len(report.Differences) < 1 {
		t.Errorf("DiffCount = %d, len(Differences) = %d, want >= 1", report.DiffCount, len(report.Differences))
	}
	sawPID := false
	for _, d := range report.Differences {
		if d.ProjectID == pid {
			sawPID = true
		}
	}
	if !sawPID {
		t.Errorf("differences %+v do not include project %s", report.Differences, pid)
	}
}

func TestReconcileMonthlyQuota_ProjectFilterAndObserver(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	rds := sharedRDS(t)
	ctx := context.Background()

	now := time.Now().UTC()
	p1 := "prj_reconcile_f1_" + newProjectID(t)
	p2 := "prj_reconcile_f2_" + newProjectID(t)
	cleanupProject(t, rds, p1)
	cleanupProject(t, rds, p2)
	insertUsageEvent(t, db, p1, "mdl_1", 10, false, now, "")
	insertUsageEvent(t, db, p2, "mdl_1", 20, false, now, "")
	if _, err := rds.DoCtx(ctx, "SET", ratelimit.MonthlyQuotaKey(p1, now), "0"); err != nil {
		t.Fatal(err)
	}
	if _, err := rds.DoCtx(ctx, "SET", ratelimit.MonthlyQuotaKey(p2, now), "0"); err != nil {
		t.Fatal(err)
	}

	var observed []ratelimit.Event
	opt := ratelimit.ReconcileOptions{
		Now:        now,
		ProjectIDs: []string{p1},
		Observer: ratelimit.ObserverFunc(func(e ratelimit.Event) {
			observed = append(observed, e)
		}),
	}
	report, err := ratelimit.ReconcileMonthlyQuota(ctx, db, rds, opt)
	if err != nil {
		t.Fatal(err)
	}
	// Only p1 was reconciled; p2 untouched.
	if got := redisInt(t, rds, ratelimit.MonthlyQuotaKey(p1, now)); got != 10 {
		t.Errorf("p1 redis = %d, want 10", got)
	}
	if got := redisInt(t, rds, ratelimit.MonthlyQuotaKey(p2, now)); got != 0 {
		t.Errorf("p2 redis = %d, want 0 (filtered out)", got)
	}
	if report.ProjectsChecked != 1 {
		t.Errorf("ProjectsChecked = %d, want 1", report.ProjectsChecked)
	}
	if len(observed) == 0 {
		t.Error("expected an observer event for the reconciliation difference")
	}
	if observed[0].Kind != ratelimit.EventReconcileDiff {
		t.Errorf("event kind = %q, want reconcile_diff", observed[0].Kind)
	}
}

func TestReconcileMonthlyQuota_NilRedisFails(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	if _, err := ratelimit.ReconcileMonthlyQuota(context.Background(), db, nil, ratelimit.ReconcileOptions{}); err == nil {
		t.Fatal("expected error for nil redis")
	}
	// Missing Redis + nil DB also errors.
	if _, err := ratelimit.ReconcileMonthlyQuota(context.Background(), nil, nil, ratelimit.ReconcileOptions{}); err == nil {
		t.Fatal("expected error for nil inputs")
	}
}

func TestReconcileMonthlyQuota_OnlyCurrentMonthPartitionNeeded(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	rds := sharedRDS(t)
	ctx := context.Background()

	now := time.Now().UTC()
	// Ensure the next month exists too (clock edge: a test running at the end
	// of a month still sees only the current month's rows).
	if _, err := partition.EnsureUpcoming(ctx, db, now); err != nil {
		t.Fatalf("EnsureUpcoming: %v", err)
	}
	pid := "prj_reconcile_next_" + newProjectID(t)
	cleanupProject(t, rds, pid)
	// A row in the next UTC month must be ignored by this month's reconcile.
	nextMonth := monthStart(now).AddDate(0, 1, 0).Add(time.Hour)
	if _, err := partition.EnsureMonth(ctx, db, "usage_events", nextMonth); err != nil {
		t.Fatalf("EnsureMonth next: %v", err)
	}
	insertUsageEvent(t, db, pid, "mdl_1", 5, false, now, "")
	insertUsageEvent(t, db, pid, "mdl_1", 500, false, nextMonth, "")

	report, err := ratelimit.ReconcileMonthlyQuota(ctx, db, rds, ratelimit.ReconcileOptions{Now: now, ProjectIDs: []string{pid}})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Projects) != 1 || report.Projects[0].UsageEventsTokens != 5 {
		t.Errorf("report = %+v, want only the current month's 5 tokens", report.Projects)
	}
}

func monthStart(t time.Time) time.Time {
	start, _ := ratelimit.MonthBounds(t)
	return start
}

// Review A6: the ratio is absolute (over- and under-counts both alert) and
// divides by max(usage_events tokens, 1) so a zero-usage project is finite.
func TestReconcileRatio(t *testing.T) {
	t.Parallel()
	cases := []struct {
		diff, tokens int64
		want         float64
	}{
		{0, 100, 0},
		{10, 10000, 0.001},
		{-10, 10000, 0.001},
		{500, 10000, 0.05},
		{-500, 10000, 0.05},
		{1, 0, 1},
		{-5, 0, 5},
	}
	for _, tc := range cases {
		if got := ratelimit.ReconcileRatio(tc.diff, tc.tokens); got != tc.want {
			t.Errorf("ReconcileRatio(%d, %d) = %v, want %v", tc.diff, tc.tokens, got, tc.want)
		}
	}
}
