package ratelimit_test

import (
	"context"
	"database/sql"
	"sync"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/partition"
	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
)

func insertUsageCost(t *testing.T, db *sql.DB, orgID, userID, projectID string, ptMicro int64, eventTime time.Time) {
	t.Helper()
	var user any
	if userID != "" {
		user = userID
	}
	_, err := db.Exec(`INSERT INTO usage_costs
		(request_id, event_time, org_id, project_id, api_key_id, user_id, model_id, model_name,
		 list_cost_micro, multiplier_micro, pt_micro)
		VALUES ($1, $2, $3, $4, 'key_reconcile', $5, 'mdl_1', 'm', $6, 1000000, $6)`,
		ids.Real("req_"), eventTime, orgID, projectID, user, ptMicro)
	if err != nil {
		t.Fatalf("insert usage_costs: %v", err)
	}
}

// T-PQ-05: ReconcilePersonalQuota recomputes each (org_id, user_id) member's
// current UTC month pt total from the usage_costs pt ledger (ignoring project
// key rows with NULL/empty user_id, other months and other orgs), corrects the
// Redis quota:personal:<org_id>:<user_id>:<yyyymm> counter, restores the
// end-of-month + 7d TTL, and reports every difference for alerting.
func TestReconcilePersonalQuota_FixesRedisFromUsageCosts(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	rds := sharedRDS(t)
	ctx := context.Background()

	now := time.Now().UTC()
	monthKey := now.Format("200601")
	orgID, userID := personalFixture(t, rds)
	otherUser := "usr_pq_other_" + newProjectID(t)
	t.Cleanup(func() {
		_, _ = rds.DelCtx(context.Background(),
			ratelimit.PersonalQuotaKey(orgID, userID, now),
			ratelimit.PersonalQuotaKey(orgID, otherUser, now))
	})
	pid := "prj_pq_rec_" + newProjectID(t)

	// Current month rows for (org, user): 100 + 250 = 350 pt micro.
	insertUsageCost(t, db, orgID, userID, pid, 100, now)
	insertUsageCost(t, db, orgID, userID, pid, 250, now)
	// A Project API Key row (user_id NULL) must not be attributed to anyone.
	if _, err := db.Exec(`INSERT INTO usage_costs
		(request_id, event_time, org_id, project_id, api_key_id, user_id, model_id, model_name,
		 list_cost_micro, multiplier_micro, pt_micro)
		VALUES ($1, $2, $3, $4, 'key_project', NULL, 'mdl_1', 'm', 999, 1000000, 999)`,
		ids.Real("req_"), now, orgID, pid); err != nil {
		t.Fatalf("insert project-key usage_cost: %v", err)
	}
	// Another member of the same org: 75.
	insertUsageCost(t, db, orgID, otherUser, pid, 75, now)
	// Previous UTC month for the same member (must be ignored).
	prev := monthStart(now).AddDate(0, -1, 0).Add(time.Hour)
	if _, err := partition.EnsureMonth(ctx, db, "usage_costs", prev); err != nil {
		t.Fatalf("EnsureMonth usage_costs prev: %v", err)
	}
	insertUsageCost(t, db, orgID, userID, pid, 5000, prev)
	// Next UTC month (clock-edge safety) must also be ignored.
	nextMonth := monthStart(now).AddDate(0, 1, 0).Add(time.Hour)
	if _, err := partition.EnsureMonth(ctx, db, "usage_costs", nextMonth); err != nil {
		t.Fatalf("EnsureMonth usage_costs next: %v", err)
	}
	insertUsageCost(t, db, orgID, userID, pid, 7000, nextMonth)
	// Another org's member with a drifted Redis counter but no ledger rows:
	// reconciled down to 0.
	otherOrg, otherOrgUser := personalFixture(t, rds)
	if _, err := rds.DoCtx(ctx, "SET", ratelimit.PersonalQuotaKey(otherOrg, otherOrgUser, now), 42); err != nil {
		t.Fatal(err)
	}

	// Redis has drifted for (org, user): 9999 vs ledger 350.
	driftedKey := ratelimit.PersonalQuotaKey(orgID, userID, now)
	if _, err := rds.DoCtx(ctx, "SET", driftedKey, 9999); err != nil {
		t.Fatal(err)
	}
	// Other member has no Redis key yet (missing counts as zero -> fixed up to 75).
	var mu sync.Mutex
	var events []ratelimit.Event
	rdsObserver := ratelimit.ObserverFunc(func(e ratelimit.Event) {
		mu.Lock()
		events = append(events, e)
		mu.Unlock()
	})

	// Restrict the run to this test's fixtures: the shared Redis holds other
	// concurrently running tests' personal counters (gateway HTTP tests), and
	// an unfiltered pass would both report their diffs and rewrite their keys.
	members := []ratelimit.PersonalMember{
		{OrgID: orgID, UserID: userID},
		{OrgID: orgID, UserID: otherUser},
		{OrgID: otherOrg, UserID: otherOrgUser},
	}
	report, err := ratelimit.ReconcilePersonalQuota(ctx, db, rds, ratelimit.ReconcilePersonalOptions{
		Now:      now,
		Members:  members,
		Observer: rdsObserver,
	})
	if err != nil {
		t.Fatalf("ReconcilePersonalQuota: %v", err)
	}
	if report.Month != monthKey {
		t.Errorf("Month = %q, want %s", report.Month, monthKey)
	}
	member := func(org, user string) *ratelimit.PersonalReconcile {
		for i := range report.Members {
			if report.Members[i].OrgID == org && report.Members[i].UserID == user {
				return &report.Members[i]
			}
		}
		return nil
	}

	got := member(orgID, userID)
	if got == nil {
		t.Fatalf("report missing member %s/%s: %+v", orgID, userID, report.Members)
	}
	if got.UsageCostsPTMicro != 350 || got.RedisBefore != 9999 || got.Diff != 9999-350 || !got.Fixed {
		t.Errorf("drifted member = %+v, want ledger 350 redis 9999 diff %d fixed", got, 9999-350)
	}
	if want := float64(9999-350) / 350; got.Ratio != want {
		t.Errorf("Ratio = %v, want %v", got.Ratio, want)
	}
	if v := redisInt(t, rds, driftedKey); v != 350 {
		t.Errorf("redis personal counter = %d after reconcile, want 350", v)
	}
	// TTL restored to end of month + 7 days.
	expiry := ratelimit.QuotaMonthExpiry(now)
	wantTTL := int64(time.Until(expiry).Milliseconds())
	if ttl := redisPttlMs(t, rds, driftedKey); ttl < wantTTL-5000 || ttl > wantTTL+5000 {
		t.Errorf("reconciled key PTTL = %dms, want ~%dms", ttl, wantTTL)
	}
	// The other member (missing Redis key = 0) was fixed up to the ledger 75.
	om := member(orgID, otherUser)
	if om == nil || om.UsageCostsPTMicro != 75 || om.RedisBefore != 0 || om.Diff != -75 || !om.Fixed {
		t.Errorf("other member = %+v, want ledger 75 redis 0 diff -75 fixed", om)
	}
	if v := redisInt(t, rds, ratelimit.PersonalQuotaKey(orgID, otherUser, now)); v != 75 {
		t.Errorf("other member redis counter = %d, want 75", v)
	}
	// The other org's drifted key with no ledger rows is corrected to 0.
	oo := member(otherOrg, otherOrgUser)
	if oo == nil || oo.UsageCostsPTMicro != 0 || oo.RedisBefore != 42 || oo.Diff != 42 || !oo.Fixed {
		t.Errorf("other org member = %+v, want ledger 0 redis 42 diff 42 fixed", oo)
	}
	if v := redisInt(t, rds, ratelimit.PersonalQuotaKey(otherOrg, otherOrgUser, now)); v != 0 {
		t.Errorf("other org member redis counter = %d, want 0", v)
	}

	// Differences: the drifted member, the other member and the other org member
	// (that is, every corrected member's diff; project-key rows never appear).
	foundDiff := map[string]bool{}
	for _, d := range report.Differences {
		foundDiff[d.OrgID+"/"+d.UserID] = true
		if d.Diff == 0 {
			t.Errorf("zero-diff entry in Differences: %+v", d)
		}
	}
	if !foundDiff[orgID+"/"+userID] || !foundDiff[orgID+"/"+otherUser] || !foundDiff[otherOrg+"/"+otherOrgUser] {
		t.Errorf("Differences = %+v, want all three corrected members", report.Differences)
	}
	// Observer got one EventReconcileDiff per corrected member, carrying the
	// org/user identity and diff.
	mu.Lock()
	diffEvents := 0
	for _, e := range events {
		if e.Kind == ratelimit.EventReconcileDiff {
			diffEvents++
			if e.OrgID == "" || e.UserID == "" {
				t.Errorf("reconcile event missing org/user identity: %+v", e)
			}
		}
	}
	mu.Unlock()
	if diffEvents != len(report.Differences) {
		t.Errorf("reconcile observer events = %d, want %d", diffEvents, len(report.Differences))
	}

	// Second run: no drift, no fixes, no new differences.
	mu.Lock()
	events = nil
	mu.Unlock()
	report2, err := ratelimit.ReconcilePersonalQuota(ctx, db, rds, ratelimit.ReconcilePersonalOptions{Now: now, Members: members, Observer: rdsObserver})
	if err != nil {
		t.Fatalf("second ReconcilePersonalQuota: %v", err)
	}
	if report2.FixedCount != 0 || len(report2.Differences) != 0 {
		t.Errorf("second run fixed %d / diffs %+v, want 0", report2.FixedCount, report2.Differences)
	}
	mu.Lock()
	if len(events) != 0 {
		t.Errorf("second run emitted events: %+v", events)
	}
	mu.Unlock()
}

// T-PQ-05: the personal reconciliation can be filtered to specific members
// (the usage jobs tests isolate from concurrent tests on the shared Redis) and
// rejects nil inputs like the project reconciliation.
func TestReconcilePersonalQuota_FilterAndNilInputs(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	rds := sharedRDS(t)
	ctx := context.Background()
	now := time.Now().UTC()

	orgID, user1 := personalFixture(t, rds)
	user2 := "usr_pq_f2_" + newProjectID(t)
	t.Cleanup(func() {
		_, _ = rds.DelCtx(ctx,
			ratelimit.PersonalQuotaKey(orgID, user1, now),
			ratelimit.PersonalQuotaKey(orgID, user2, now))
	})
	pid := "prj_pq_rec_f_" + newProjectID(t)
	insertUsageCost(t, db, orgID, user1, pid, 111, now)
	insertUsageCost(t, db, orgID, user2, pid, 222, now)
	if _, err := rds.DoCtx(ctx, "SET", ratelimit.PersonalQuotaKey(orgID, user1, now), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := rds.DoCtx(ctx, "SET", ratelimit.PersonalQuotaKey(orgID, user2, now), 0); err != nil {
		t.Fatal(err)
	}

	report, err := ratelimit.ReconcilePersonalQuota(ctx, db, rds, ratelimit.ReconcilePersonalOptions{
		Now:     now,
		Members: []ratelimit.PersonalMember{{OrgID: orgID, UserID: user1}},
	})
	if err != nil {
		t.Fatalf("ReconcilePersonalQuota: %v", err)
	}
	if report.MembersChecked != 1 {
		t.Errorf("MembersChecked = %d, want 1", report.MembersChecked)
	}
	if v := redisInt(t, rds, ratelimit.PersonalQuotaKey(orgID, user1, now)); v != 111 {
		t.Errorf("filtered member counter = %d, want 111", v)
	}
	if v := redisInt(t, rds, ratelimit.PersonalQuotaKey(orgID, user2, now)); v != 0 {
		t.Errorf("unfiltered member counter = %d, want 0 (untouched)", v)
	}

	if _, err := ratelimit.ReconcilePersonalQuota(ctx, db, nil, ratelimit.ReconcilePersonalOptions{}); err == nil {
		t.Error("expected error for nil redis")
	}
	if _, err := ratelimit.ReconcilePersonalQuota(ctx, nil, rds, ratelimit.ReconcilePersonalOptions{}); err == nil {
		t.Error("expected error for nil database")
	}
}
