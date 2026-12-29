package jobs_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/apikey"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/metering"
	"github.com/poorCode/sass-platform/backend/internal/partition"
	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
	"github.com/poorCode/sass-platform/backend/usage/internal/jobs"
)

type obs struct {
	mu      sync.Mutex
	signals []metering.Signal
}

func (o *obs) Observe(s metering.Signal) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.signals = append(o.signals, s)
}

// noPersonalMembers returns a personal-quota reconciliation filter that matches
// no member, so a daily run in one test never scans or corrects the personal
// counters other concurrently running tests keep on the shared Redis.
func noPersonalMembers(t *testing.T) []ratelimit.PersonalMember {
	t.Helper()
	return []ratelimit.PersonalMember{{OrgID: "org_none_" + t.Name(), UserID: "usr_none_" + t.Name()}}
}

func (o *obs) kinds() map[metering.SignalKind]int {
	o.mu.Lock()
	defer o.mu.Unlock()
	m := map[metering.SignalKind]int{}
	for _, s := range o.signals {
		m[s.Kind]++
	}
	return m
}

func TestRunDaily_RunsAllScheduledTasks(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	rds := dbtest.Redis(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 16, 3, 0, 0, 0, time.UTC)
	for _, tb := range []string{"usage_events", "call_records", "usage_aggregates", "usage_costs"} {
		if _, err := partition.EnsureMonth(ctx, db, tb, now); err != nil {
			t.Fatal(err)
		}
	}
	// Seed an event yesterday and a drifted Redis monthly quota counter for
	// the current month, so rebuild + reconciliation both have work to do.
	// A unique project id isolates the shared Redis quota counter from other
	// concurrently running test binaries.
	projID := "prj_jobs_" + strings.ToLower(ids.Real(""))
	yesterday := now.AddDate(0, 0, -1)
	if _, err := db.Exec(`INSERT INTO usage_events (request_id, org_id, project_id, api_key_id, model_id, model_name, input_tokens, output_tokens, total_tokens, status, event_time)
		VALUES ('req_y', 'org_1', $2, 'key_1', 'm', 'm', 8, 2, 10, 'success', $1)`, yesterday, projID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO usage_aggregates (granularity, bucket_start, org_id, project_id, api_key_id, model_id, requests, total_tokens)
		VALUES ('day', $1, 'org_1', $2, 'key_1', 'm', 1, 999)`, time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC), projID); err != nil {
		t.Fatal(err)
	}
	qkey := ratelimit.MonthlyQuotaKey(projID, now)
	if _, err := rds.DoCtx(ctx, "SET", qkey, 999, "EX", 3600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = rds.DoCtx(context.Background(), "DEL", qkey) })

	probeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer probeSrv.Close()
	if _, err := db.Exec(`INSERT INTO models (id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens, status)
		VALUES ('mdl_jobs', 'm-jobs', 'openai', 'openai/m-jobs', '{text}', 128000, 4096, 'active')`); err != nil {
		t.Fatal(err)
	}

	o := &obs{}
	clk := clock.NewFake(now)
	runner := jobs.New(db, rds, jobs.Config{
		Clock:               clk,
		LookbackDays:        2,
		ProbeEndpoints:      []string{probeSrv.URL},
		Observer:            o,
		LockKey:             0x1234abcd,
		ReconcileProjectIDs: []string{projID},
		ReconcilePersonal:   noPersonalMembers(t),
	})
	rep, err := runner.RunDaily(ctx)
	if err != nil {
		t.Fatalf("RunDaily: %v", err)
	}
	if rep.Skipped {
		t.Fatal("RunDaily skipped unexpectedly")
	}
	// Rebuild corrected the drifted day bucket.
	var total int64
	if err := db.QueryRow(`SELECT total_tokens FROM usage_aggregates WHERE granularity='day' AND bucket_start=$1 AND project_id=$2`,
		time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC), projID).Scan(&total); err != nil {
		t.Fatal(err)
	}
	if total != 10 {
		t.Fatalf("rebuilt total = %d, want 10", total)
	}
	// Reconciliation fixed the Redis monthly quota counter to 10.
	got, err := rds.GetCtx(ctx, qkey)
	if err != nil || got != "10" {
		t.Fatalf("redis monthly counter = %q (err %v), want 10", got, err)
	}
	if rep.Reconcile == nil || rep.Reconcile.FixedCount != 1 || rep.Reconcile.Month != "202612" {
		t.Fatalf("reconcile report = %+v", rep.Reconcile)
	}
	if kinds := o.kinds(); kinds[metering.SignalReconcileDiff] != 1 || kinds[metering.SignalRebuild] != 1 {
		t.Fatalf("signals = %v", kinds)
	}
	// Review A6: the reconcile diff signal carries the ratio in the alerting
	// unit (|diff| / usage_events tokens = |999-10| / 10) as well as the raw
	// token diff in Count; the signal time comes from the injected clock.
	var diffSig *metering.Signal
	o.mu.Lock()
	for i := range o.signals {
		if o.signals[i].Kind == metering.SignalReconcileDiff {
			diffSig = &o.signals[i]
		}
	}
	o.mu.Unlock()
	if diffSig == nil {
		t.Fatal("missing reconcile_diff signal")
	}
	if diffSig.Count != 999-10 {
		t.Errorf("reconcile diff Count = %d, want %d", diffSig.Count, 999-10)
	}
	if want := float64(999-10) / 10; diffSig.Ratio != want {
		t.Errorf("reconcile diff Ratio = %v, want %v", diffSig.Ratio, want)
	}
	if !diffSig.Time.Equal(now) {
		t.Errorf("reconcile diff Time = %v, want injected clock %v", diffSig.Time, now)
	}
	if rep.Rebuild == nil || len(rep.Rebuild.Days) != 2 {
		t.Fatalf("rebuild report = %+v", rep.Rebuild)
	}
	if rep.Probe == nil || rep.Probe.Checked != 1 || rep.Probe.OK != 1 {
		t.Fatalf("probe report = %+v", rep.Probe)
	}
	if rep.Retention == nil {
		t.Fatal("retention report missing")
	}
}

// The daily job is single-instance safe across replicas: a second replica
// cannot acquire the advisory lock and returns Skipped.
func TestRunDaily_AdvisoryLockMakesReplicasSafe(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	rds := dbtest.Redis(t)
	ctx := context.Background()
	r2 := jobs.New(db, rds, jobs.Config{Clock: clock.NewFake(time.Date(2026, 12, 16, 3, 0, 0, 0, time.UTC)), LockKey: 0x1234abce, ReconcileProjectIDs: []string{"prj_none_" + t.Name()}, ReconcilePersonal: noPersonalMembers(t)})
	// Hold the lock on a dedicated connection (simulating replica 1 mid-run).
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var locked bool
	if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock($1)`, int64(0x1234abce)).Scan(&locked); err != nil || !locked {
		t.Fatalf("pre-lock: %v %v", locked, err)
	}
	rep, err := r2.RunDaily(ctx)
	if err != nil {
		t.Fatalf("RunDaily: %v", err)
	}
	if !rep.Skipped {
		t.Fatalf("expected Skipped while lock held: %+v", rep)
	}
	_, _ = conn.ExecContext(ctx, `SELECT pg_advisory_unlock($1)`, int64(0x1234abce))
	rep, err = r2.RunDaily(ctx)
	if err != nil || rep.Skipped {
		t.Fatalf("after unlock: %+v err %v", rep, err)
	}
}

// Run loops on the configured intervals and stops on context cancel.
func TestRun_StopsOnContextCancel(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	rds := dbtest.Redis(t)
	runner := jobs.New(db, rds, jobs.Config{
		Clock:               clock.NewFake(time.Date(2026, 12, 16, 3, 0, 0, 0, time.UTC)),
		LockKey:             0x1234abcf,
		Interval:            20 * time.Millisecond,
		ReconcileProjectIDs: []string{"prj_none_" + t.Name()},
		ReconcilePersonal:   noPersonalMembers(t),
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- runner.Run(ctx) }()
	time.Sleep(60 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err != nil && err != context.Canceled {
			t.Fatalf("Run err = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not stop")
	}
}

// Zero-value config falls back to the documented defaults (system clock,
// default advisory lock key, 24h interval), and a nil database is rejected
// with an error rather than panicking.
func TestNew_DefaultsAndNilDatabase(t *testing.T) {
	runner := jobs.New(nil, nil, jobs.Config{})
	if _, err := runner.RunDaily(context.Background()); err == nil {
		t.Fatal("RunDaily with nil database: want error, got nil")
	}
}

// The probe is disable-able via config (e.g. no endpoints → skipped, not an
// error) and mismatches do not fail the daily run.
func TestRunDaily_ProbeDisabledWhenNoEndpoints(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	rds := dbtest.Redis(t)
	runner := jobs.New(db, rds, jobs.Config{Clock: clock.NewFake(time.Date(2026, 12, 16, 3, 0, 0, 0, time.UTC)), LockKey: 0x1234abd0, ReconcileProjectIDs: []string{"prj_none_" + t.Name()}, ReconcilePersonal: noPersonalMembers(t)})
	rep, err := runner.RunDaily(context.Background())
	if err != nil {
		t.Fatalf("RunDaily: %v", err)
	}
	if rep.Probe != nil {
		t.Fatalf("probe ran without endpoints: %+v", rep.Probe)
	}
}

// Review A13: a retention cleanup failure is non-fatal: it is reported via
// SignalRetention, the daily run returns no error, and later steps (the
// catalog probe) still run.
func TestRunDaily_RetentionFailureDoesNotStopLaterSteps(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	rds := dbtest.Redis(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 16, 3, 0, 0, 0, time.UTC)
	for _, tb := range []string{"usage_events", "call_records", "usage_aggregates", "usage_costs"} {
		if _, err := partition.EnsureMonth(ctx, db, tb, now); err != nil {
			t.Fatal(err)
		}
	}
	probeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer probeSrv.Close()
	if _, err := db.Exec(`INSERT INTO models (id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens, status)
		VALUES ('mdl_jobs2', 'm-jobs2', 'openai', 'openai/m-jobs2', '{text}', 128000, 4096, 'active')`); err != nil {
		t.Fatal(err)
	}
	// Force the retention row cleanup to fail (missing table) after the
	// partition step succeeds.
	if _, err := db.Exec(`DROP TABLE sessions`); err != nil {
		t.Fatal(err)
	}

	o := &obs{}
	runner := jobs.New(db, rds, jobs.Config{
		Clock:               clock.NewFake(now),
		LookbackDays:        1,
		ProbeEndpoints:      []string{probeSrv.URL},
		Observer:            o,
		LockKey:             0x1234abd1,
		ReconcileProjectIDs: []string{"prj_none_" + t.Name()},
		ReconcilePersonal:   noPersonalMembers(t),
	})
	rep, err := runner.RunDaily(ctx)
	if err != nil {
		t.Fatalf("RunDaily must tolerate a retention failure: %v", err)
	}
	if rep.Retention != nil {
		t.Errorf("Retention report = %+v, want nil after failure", rep.Retention)
	}
	if rep.Probe == nil || rep.Probe.Checked != 1 || rep.Probe.OK != 1 {
		t.Fatalf("catalog probe did not run after retention failure: %+v", rep.Probe)
	}
	var retSig *metering.Signal
	o.mu.Lock()
	for i := range o.signals {
		if o.signals[i].Kind == metering.SignalRetention {
			retSig = &o.signals[i]
		}
	}
	o.mu.Unlock()
	if retSig == nil || !strings.HasPrefix(retSig.Detail, "error: ") {
		t.Fatalf("retention failure signal = %+v, want SignalRetention with error detail", retSig)
	}
}

// T-PQ-05: the daily run also reconciles each member's personal pt counter
// from the usage_costs pt ledger (usage_costs SUM(pt_micro) for the current
// UTC month), reports the result in DailyReport.PersonalReconcile, corrects
// the Redis personal counter and emits a reconcile_diff signal for the diff.
func TestRunDaily_PersonalQuotaReconciliation(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	rds := dbtest.Redis(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 16, 3, 0, 0, 0, time.UTC)
	for _, tb := range []string{"usage_events", "call_records", "usage_aggregates", "usage_costs"} {
		if _, err := partition.EnsureMonth(ctx, db, tb, now); err != nil {
			t.Fatal(err)
		}
	}
	suffix := strings.ToLower(ids.Real(""))
	orgID := "org_jobs_pq_" + suffix
	userID := "usr_jobs_pq_" + suffix
	pkey := ratelimit.PersonalQuotaKey(orgID, userID, now)
	t.Cleanup(func() {
		_, _ = rds.DelCtx(context.Background(), pkey,
			apikey.PersonalQuotaCacheKey(orgID, userID))
	})

	// Ledger rows for the member this month: 120 + 80 = 200 micro-pt, plus a
	// Project API Key row (NULL user_id) that must be ignored.
	if _, err := db.Exec(`INSERT INTO usage_costs (request_id, event_time, org_id, project_id, api_key_id, user_id, model_id, model_name, list_cost_micro, multiplier_micro, pt_micro)
		VALUES ('req_pq1', $1, $2, 'prj_1', 'key_p', $3, 'm', 'm', 120, 1000000, 120),
		       ('req_pq2', $1, $2, 'prj_1', 'key_p', $3, 'm', 'm', 80, 1000000, 80),
		       ('req_pq3', $1, $2, 'prj_1', 'key_proj', NULL, 'm', 'm', 500, 1000000, 500)`,
		now, orgID, userID); err != nil {
		t.Fatal(err)
	}
	// Drifted Redis counter: 999 vs ledger 200.
	if _, err := rds.DoCtx(ctx, "SET", pkey, 999); err != nil {
		t.Fatal(err)
	}

	o := &obs{}
	runner := jobs.New(db, rds, jobs.Config{
		Clock:               clock.NewFake(now),
		LookbackDays:        1,
		Observer:            o,
		LockKey:             0x1234abe0,
		ReconcileProjectIDs: []string{"prj_none_pq_" + suffix},
		ReconcilePersonal:   []ratelimit.PersonalMember{{OrgID: orgID, UserID: userID}},
	})
	rep, err := runner.RunDaily(ctx)
	if err != nil {
		t.Fatalf("RunDaily: %v", err)
	}
	if rep.Skipped {
		t.Fatal("RunDaily skipped unexpectedly")
	}
	if rep.PersonalReconcile == nil || rep.PersonalReconcile.Month != "202612" ||
		rep.PersonalReconcile.FixedCount != 1 || rep.PersonalReconcile.MembersChecked != 1 {
		t.Fatalf("personal reconcile report = %+v", rep.PersonalReconcile)
	}
	if got, err := rds.GetCtx(ctx, pkey); err != nil || got != "200" {
		t.Fatalf("redis personal counter = %q (err %v), want 200", got, err)
	}
	// A reconcile_diff signal is emitted for the personal correction with the
	// raw pt diff and ratio, and the org/user detail.
	var personalSig *metering.Signal
	o.mu.Lock()
	for i := range o.signals {
		if o.signals[i].Kind == metering.SignalReconcileDiff && o.signals[i].OrgID == orgID && o.signals[i].UserID == userID {
			personalSig = &o.signals[i]
		}
	}
	o.mu.Unlock()
	if personalSig == nil {
		t.Fatalf("missing personal reconcile_diff signal in %+v", o.signals)
	}
	if personalSig.Count != 999-200 {
		t.Errorf("personal diff Count = %d, want %d", personalSig.Count, 999-200)
	}
	if want := float64(999-200) / 200; personalSig.Ratio != want {
		t.Errorf("personal diff Ratio = %v, want %v", personalSig.Ratio, want)
	}
	if !personalSig.Time.Equal(now) {
		t.Errorf("personal diff Time = %v, want injected clock %v", personalSig.Time, now)
	}
}
