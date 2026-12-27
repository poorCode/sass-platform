package personalquota_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/personalquota"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/partition"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
	"github.com/poorCode/sass-platform/backend/internal/tenant"
)

const (
	testOrgID   = "org_01PQVCTEST000000000000001"
	otherOrgID  = "org_01PQVCTEST000000000000002"
	ownerUserID = "usr_pq_owner"
	devUserID   = "usr_pq_dev"
	viewerID    = "usr_pq_viewer"
)

type fixture struct {
	t   *testing.T
	db  *sql.DB
	now time.Time
	svc *personalquota.Service
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db, _ := dbtest.TempDB(t)
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	for _, table := range []string{"usage_costs", "usage_aggregates"} {
		for i := -1; i <= 1; i++ {
			if _, err := partition.EnsureMonth(context.Background(), db, table, now.AddDate(0, i, 0)); err != nil {
				t.Fatalf("ensure %s partition: %v", table, err)
			}
		}
	}
	f := &fixture{
		t:   t,
		db:  db,
		now: now,
		svc: personalquota.NewService(db, clock.NewFake(now), personalquota.Config{DefaultMonthlyPTMicro: 200_000_000}),
	}
	f.mustExec(`INSERT INTO organizations (id, name, status) VALUES ($1, 'Acme', 'active'), ($2, 'Other', 'active')`, testOrgID, otherOrgID)
	f.mustExec(`INSERT INTO users (user_id, email, password_hash, status) VALUES
		($1, 'owner@pq.test', 'x', 'active'), ($2, 'dev@pq.test', 'x', 'active'),
		($3, 'viewer@pq.test', 'x', 'active'), ('usr_pq_outsider', 'out@pq.test', 'x', 'active')`,
		ownerUserID, devUserID, viewerID)
	f.mustExec(`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES
		('mem_pq_owner', $1, $4, 'owner', 'active'),
		('mem_pq_dev', $2, $4, 'developer', 'active'),
		('mem_pq_viewer', $3, $4, 'viewer', 'active'),
		('mem_pq_other', 'usr_pq_outsider', $5, 'owner', 'active'),
		('mem_pq_other_owner', $1, $5, 'owner', 'active')`,
		ownerUserID, devUserID, viewerID, testOrgID, otherOrgID)
	return f
}

func (f *fixture) mustExec(q string, args ...any) {
	f.t.Helper()
	if _, err := f.db.Exec(q, args...); err != nil {
		f.t.Fatalf("exec %q: %v", q, err)
	}
}

func (f *fixture) sess(userID, role string) *auth.Session {
	return &auth.Session{UserID: userID, CurrentOrgID: testOrgID, Role: role, Email: userID + "@pq.test"}
}

func (f *fixture) scope(orgID string) tenant.Scope {
	f.t.Helper()
	sc, err := tenant.NewScope(orgID)
	if err != nil {
		f.t.Fatal(err)
	}
	return sc
}

func (f *fixture) seedQuota(orgID, userID string, monthly int64) {
	f.t.Helper()
	f.mustExec(`INSERT INTO personal_quotas (org_id, user_id, monthly_pt_micro, updated_by)
		VALUES ($1, $2, $3, 'usr_pq_owner')`, orgID, userID, monthly)
}

func (f *fixture) seedCost(orgID, reqID, userID any, at time.Time, pt int64) {
	f.t.Helper()
	f.mustExec(`INSERT INTO usage_costs
		(request_id, event_time, org_id, project_id, api_key_id, user_id, model_id, model_name,
		 list_cost_micro, multiplier_micro, pt_micro)
		VALUES ($1, $2, $3, 'prj_q', 'pky_q', $4, 'mdl_gpt', 'gpt-x', $5, 1000000, $5)`,
		reqID, at.UTC(), orgID, userID, pt)
}

func (f *fixture) seedDayAgg(orgID, modelID, userID string, day time.Time, reqs, tokens int64) {
	f.t.Helper()
	f.mustExec(`INSERT INTO usage_aggregates
		(granularity, bucket_start, org_id, project_id, api_key_id, model_id, user_id,
		 requests, input_tokens, output_tokens, cache_read_tokens, total_tokens)
		VALUES ('day', $1, $2, 'prj_' || $2, 'pky_q', $3, $4, $5, $6, 0, 0, $6)`,
		day.UTC(), orgID, modelID, userID, reqs, tokens)
}

func wantAppErr(t *testing.T, err error, status int, code string) *apperror.Error {
	t.Helper()
	if err == nil {
		t.Fatalf("expected %d %s, got nil", status, code)
	}
	var ae *apperror.Error
	if !errors.As(err, &ae) {
		t.Fatalf("err = %v (%T), want *apperror.Error", err, err)
	}
	if ae.Status != status || ae.Code != code {
		t.Fatalf("err = %d %q, want %d %q", ae.Status, ae.Code, status, code)
	}
	return ae
}

func TestResolve_DefaultSetZeroAndScoping(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	scope := f.scope(testOrgID)

	// No personal_quotas row → platform default, source "default".
	monthly, source, err := personalquota.Resolve(ctx, f.db, scope, devUserID, 200_000_000)
	if err != nil || monthly != 200_000_000 || source != personalquota.SourceDefault {
		t.Fatalf("Resolve(default) = %d %q %v", monthly, source, err)
	}
	// Non-positive default falls back to 200 pt (200_000_000 micro-pt).
	monthly, source, err = personalquota.Resolve(ctx, f.db, scope, devUserID, 0)
	if err != nil || monthly != 200_000_000 || source != personalquota.SourceDefault {
		t.Fatalf("Resolve(default fallback) = %d %q %v", monthly, source, err)
	}
	// Explicit set row.
	f.seedQuota(testOrgID, devUserID, 350_000_000)
	monthly, source, err = personalquota.Resolve(ctx, f.db, scope, devUserID, 200_000_000)
	if err != nil || monthly != 350_000_000 || source != personalquota.SourceSet {
		t.Fatalf("Resolve(set) = %d %q %v", monthly, source, err)
	}
	// Explicit zero row = 禁止调用 (source set, value 0 — not the default).
	f.seedQuota(testOrgID, viewerID, 0)
	monthly, source, err = personalquota.Resolve(ctx, f.db, scope, viewerID, 200_000_000)
	if err != nil || monthly != 0 || source != personalquota.SourceSet {
		t.Fatalf("Resolve(zero) = %d %q %v", monthly, source, err)
	}
	// Another org's row for the same user id is never visible (tenant scope).
	f.seedQuota(otherOrgID, ownerUserID, 999_000_000)
	monthly, source, err = personalquota.Resolve(ctx, f.db, scope, ownerUserID, 200_000_000)
	if err != nil || monthly != 200_000_000 || source != personalquota.SourceDefault {
		t.Fatalf("Resolve(other org row) = %d %q %v, want default", monthly, source, err)
	}
	// Works inside a transaction too (q is a tenant.Execer: *sql.Tx).
	tx, err := f.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	monthly, source, err = personalquota.Resolve(ctx, tx, scope, devUserID, 200_000_000)
	if err != nil || monthly != 350_000_000 || source != personalquota.SourceSet {
		t.Fatalf("Resolve(tx) = %d %q %v", monthly, source, err)
	}
}

func TestGet_DefaultQuotaWithMonthUsageAndKPI(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()

	// Ledger rows for dev in the current UTC month (June 2026): 12.5 + 7.5 pt.
	f.seedCost(testOrgID, "req_pq_1", devUserID, time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC), 12_500_000)
	f.seedCost(testOrgID, "req_pq_2", devUserID, time.Date(2026, 6, 15, 9, 30, 0, 0, time.UTC), 7_500_000)
	// Outside the period: previous month and next month are excluded.
	f.seedCost(testOrgID, "req_pq_prev", devUserID, time.Date(2026, 5, 31, 23, 59, 59, 0, time.UTC), 50_000_000)
	f.seedCost(testOrgID, "req_pq_next", devUserID, time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC), 60_000_000)
	// Noise: another member, a project-key ledger row (user_id NULL) and
	// another org.
	f.seedCost(testOrgID, "req_pq_other_user", viewerID, time.Date(2026, 6, 10, 0, 0, 0, 0, time.UTC), 40_000_000)
	f.seedCost(testOrgID, "req_pq_null", nil, time.Date(2026, 6, 10, 0, 0, 0, 0, time.UTC), 30_000_000)
	f.seedCost(otherOrgID, "req_pq_other_org", devUserID, time.Date(2026, 6, 10, 0, 0, 0, 0, time.UTC), 20_000_000)

	// Day aggregates (user dimension): 2 requests / 1000 tokens on gpt-x and
	// 1 request / 300 tokens on claude-x; hour rows and other users/orgs are
	// ignored by the KPI query.
	day := time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC)
	f.seedDayAgg(testOrgID, "mdl_gpt", devUserID, day, 2, 1000)
	f.seedDayAgg(testOrgID, "mdl_claude", devUserID, day.AddDate(0, 0, -5), 1, 300)
	f.mustExec(`INSERT INTO usage_aggregates
		(granularity, bucket_start, org_id, project_id, api_key_id, model_id, user_id, requests, total_tokens)
		VALUES ('hour', $1, $2, 'prj_' || $2, 'pky_q', 'mdl_gpt', $3, 9, 900)`,
		day.Add(10*time.Hour), testOrgID, devUserID)
	f.seedDayAgg(testOrgID, "mdl_gpt", viewerID, day, 4, 400)
	f.seedDayAgg(testOrgID, "mdl_gpt", devUserID, time.Date(2026, 5, 20, 0, 0, 0, 0, time.UTC), 7, 700)
	f.seedDayAgg(otherOrgID, "mdl_gpt", devUserID, day, 8, 800)

	v, err := f.svc.Get(ctx, f.sess(devUserID, rbac.RoleDeveloper))
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if v.MonthlyPTMicro != 200_000_000 || v.UsedPTMicro != 20_000_000 || v.RemainingPTMicro != 180_000_000 {
		t.Fatalf("quota = %d / used %d / remaining %d", v.MonthlyPTMicro, v.UsedPTMicro, v.RemainingPTMicro)
	}
	if v.Source != personalquota.SourceDefault || v.DefaultMonthlyPTMicro != 200_000_000 || v.Exhausted {
		t.Fatalf("source/default/exhausted = %q/%d/%v", v.Source, v.DefaultMonthlyPTMicro, v.Exhausted)
	}
	if !v.PeriodStart.Equal(time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)) ||
		!v.PeriodEnd.Equal(time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("period = %v .. %v", v.PeriodStart, v.PeriodEnd)
	}
	if v.Month.Requests != 3 || v.Month.TotalTokens != 1300 || v.Month.PTMicro != 20_000_000 || v.Month.CoveredModels != 2 {
		t.Fatalf("month kpi = %+v", v.Month)
	}
}

func TestGet_SetQuotaOverspentAndZeroExhausted(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.seedCost(testOrgID, "req_pq_v", viewerID, time.Date(2026, 6, 5, 1, 0, 0, 0, time.UTC), 42_500_000)

	// Admin-set quota lower than used: remaining is negative, exhausted true,
	// source "set".
	f.seedQuota(testOrgID, viewerID, 40_000_000)
	v, err := f.svc.Get(ctx, f.sess(viewerID, rbac.RoleViewer))
	if err != nil {
		t.Fatalf("Get overspent: %v", err)
	}
	if v.MonthlyPTMicro != 40_000_000 || v.UsedPTMicro != 42_500_000 || v.RemainingPTMicro != -2_500_000 {
		t.Fatalf("overspent view = %+v", v)
	}
	if v.Source != personalquota.SourceSet || !v.Exhausted || v.Month.PTMicro != 42_500_000 {
		t.Fatalf("overspent flags = %+v", v)
	}

	// Explicit 0 quota (禁止调用): exhausted even with zero usage.
	f.seedQuota(testOrgID, devUserID, 0)
	v, err = f.svc.Get(ctx, f.sess(devUserID, rbac.RoleDeveloper))
	if err != nil {
		t.Fatalf("Get zero quota: %v", err)
	}
	if v.MonthlyPTMicro != 0 || v.UsedPTMicro != 0 || v.RemainingPTMicro != 0 || v.Source != personalquota.SourceSet || !v.Exhausted {
		t.Fatalf("zero quota view = %+v", v)
	}
}

func TestGet_CustomDefaultConfigAndPermissionErrors(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()

	// Configured default is honoured by NewService and reported in the view.
	svc := personalquota.NewService(f.db, clock.NewFake(f.now), personalquota.Config{DefaultMonthlyPTMicro: 500_000_000})
	if svc.DefaultMicro() != 500_000_000 {
		t.Fatalf("DefaultMicro = %d, want 500000000", svc.DefaultMicro())
	}
	v, err := svc.Get(ctx, f.sess(devUserID, rbac.RoleViewer))
	if err != nil || v.MonthlyPTMicro != 500_000_000 || v.DefaultMonthlyPTMicro != 500_000_000 ||
		v.Source != personalquota.SourceDefault || v.RemainingPTMicro != 500_000_000 {
		t.Fatalf("custom default view = %+v %v", v, err)
	}
	if got := personalquota.NewService(f.db, nil, personalquota.Config{}).DefaultMicro(); got != 200_000_000 {
		t.Fatalf("zero config DefaultMicro = %d, want 200000000", got)
	}

	// No session / no membership in the org → 401 / 403.
	_, err = f.svc.Get(ctx, nil)
	wantAppErr(t, err, 401, "unauthenticated")
	_, err = f.svc.Get(ctx, f.sess("usr_pq_outsider", rbac.RoleOwner))
	wantAppErr(t, err, 403, "forbidden")
	_, err = f.svc.Get(ctx, &auth.Session{UserID: devUserID, CurrentOrgID: ""})
	wantAppErr(t, err, 401, "unauthenticated")
}

func TestUsedPTAndMonthKPIFor_DirectHelpers(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	scope := f.scope(testOrgID)
	start := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)

	f.seedCost(testOrgID, "req_pq_d1", devUserID, time.Date(2026, 6, 2, 0, 0, 0, 0, time.UTC), 1_200_000)
	f.seedCost(testOrgID, "req_pq_d2", devUserID, time.Date(2026, 6, 30, 23, 59, 59, 0, time.UTC), 800_000)
	f.seedCost(testOrgID, "req_pq_de", devUserID, end, 9_000_000) // at the exclusive upper bound
	used, err := personalquota.UsedPT(ctx, f.db, scope, devUserID, start, end)
	if err != nil || used != 2_000_000 {
		t.Fatalf("UsedPT = %d %v, want 2000000", used, err)
	}
	// A user with no ledger rows sums to 0.
	used, err = personalquota.UsedPT(ctx, f.db, scope, viewerID, start, end)
	if err != nil || used != 0 {
		t.Fatalf("UsedPT(empty) = %d %v", used, err)
	}

	// MonthKPIFor aggregates day rows in [start, end) and counts distinct
	// models; PTMicro is left for the caller to fill from UsedPT.
	day := time.Date(2026, 6, 3, 0, 0, 0, 0, time.UTC)
	f.seedDayAgg(testOrgID, "mdl_gpt", viewerID, day, 2, 200)
	f.seedDayAgg(testOrgID, "mdl_claude", viewerID, day, 1, 100)
	f.seedDayAgg(testOrgID, "mdl_gpt", viewerID, end, 9, 900) // outside
	kpi, err := personalquota.MonthKPIFor(ctx, f.db, scope, viewerID, start, end)
	if err != nil {
		t.Fatalf("MonthKPIFor: %v", err)
	}
	if kpi.Requests != 3 || kpi.TotalTokens != 300 || kpi.CoveredModels != 2 || kpi.PTMicro != 0 {
		t.Fatalf("MonthKPIFor = %+v", kpi)
	}
	// No activity: zeros.
	kpi, err = personalquota.MonthKPIFor(ctx, f.db, scope, ownerUserID, start, end)
	if err != nil || kpi.Requests != 0 || kpi.TotalTokens != 0 || kpi.CoveredModels != 0 {
		t.Fatalf("MonthKPIFor(empty) = %+v %v", kpi, err)
	}
}

func TestBatchMemberQuotas(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	scope := f.scope(testOrgID)

	// dev has an explicit set quota, viewer defaults, owner default with
	// usage; another org's row for owner must not leak.
	f.seedQuota(testOrgID, devUserID, 350_000_000)
	f.seedQuota(otherOrgID, ownerUserID, 999_000_000)
	f.seedCost(testOrgID, "req_pq_b1", ownerUserID, time.Date(2026, 6, 4, 0, 0, 0, 0, time.UTC), 12_000_000)
	f.seedCost(testOrgID, "req_pq_b2", devUserID, time.Date(2026, 6, 4, 0, 0, 0, 0, time.UTC), 5_000_000)
	// Genuine other-org ledger row for the same user must not leak into the
	// batch totals.
	f.seedCost(otherOrgID, "req_pq_b_other_org", ownerUserID, time.Date(2026, 6, 4, 0, 0, 0, 0, time.UTC), 77_000_000)

	got, err := personalquota.BatchMemberQuotas(ctx, f.db, scope, []string{ownerUserID, devUserID, viewerID}, 200_000_000, f.now)
	if err != nil {
		t.Fatalf("BatchMemberQuotas: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("batch = %+v", got)
	}
	if q := got[ownerUserID]; q.MonthlyPTMicro != 200_000_000 || q.UsedPTMicro != 12_000_000 || q.Source != personalquota.SourceDefault {
		t.Fatalf("owner quota = %+v", q)
	}
	if q := got[devUserID]; q.MonthlyPTMicro != 350_000_000 || q.UsedPTMicro != 5_000_000 || q.Source != personalquota.SourceSet {
		t.Fatalf("dev quota = %+v", q)
	}
	if q := got[viewerID]; q.MonthlyPTMicro != 200_000_000 || q.UsedPTMicro != 0 || q.Source != personalquota.SourceDefault {
		t.Fatalf("viewer quota = %+v", q)
	}
	// Zero/negative default falls back to 200 pt.
	got, err = personalquota.BatchMemberQuotas(ctx, f.db, scope, []string{viewerID}, 0, f.now)
	if err != nil || got[viewerID].MonthlyPTMicro != 200_000_000 {
		t.Fatalf("batch zero default = %+v %v", got, err)
	}
	// Empty member list → empty map, nil error.
	got, err = personalquota.BatchMemberQuotas(ctx, f.db, scope, nil, 200_000_000, f.now)
	if err != nil || len(got) != 0 {
		t.Fatalf("batch empty = %+v %v", got, err)
	}
	// Unknown ids get the default quota with zero usage.
	got, err = personalquota.BatchMemberQuotas(ctx, f.db, scope, []string{"usr_missing"}, 200_000_000, f.now)
	if err != nil || got["usr_missing"].MonthlyPTMicro != 200_000_000 || got["usr_missing"].Source != personalquota.SourceDefault {
		t.Fatalf("batch missing = %+v %v", got, err)
	}
}

// Error paths: a closed database surfaces wrapped errors from every query
// helper (and from Get) instead of panicking or returning silent zero values.
func TestQueries_PropagateDatabaseErrors(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	scope := func() tenant.Scope {
		sc, err := tenant.NewScope(testOrgID)
		if err != nil {
			t.Fatal(err)
		}
		return sc
	}()
	_ = db.Close()
	ctx := context.Background()
	start := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)

	if _, _, err := personalquota.Resolve(ctx, db, scope, devUserID, 200_000_000); err == nil {
		t.Error("Resolve on closed DB returned nil error")
	}
	if _, err := personalquota.UsedPT(ctx, db, scope, devUserID, start, end); err == nil {
		t.Error("UsedPT on closed DB returned nil error")
	}
	if _, err := personalquota.MonthKPIFor(ctx, db, scope, devUserID, start, end); err == nil {
		t.Error("MonthKPIFor on closed DB returned nil error")
	}
	if _, err := personalquota.BatchMemberQuotas(ctx, db, scope, []string{devUserID}, 200_000_000, now); err == nil {
		t.Error("BatchMemberQuotas on closed DB returned nil error")
	}
	svc := personalquota.NewService(db, clock.NewFake(now), personalquota.Config{})
	// Get performs the membership check first; a closed DB fails that query
	// with a non-app error (500 internal_error upstream), not nil.
	if v, err := svc.Get(ctx, &auth.Session{UserID: devUserID, CurrentOrgID: testOrgID, Role: rbac.RoleViewer}); err == nil {
		t.Fatalf("Get on closed DB = %+v, want error", v)
	}
}

// SetTx is the single write path for the effective personal quota: it upserts
// personal_quotas (monthly_pt_micro, updated_by, updated_at) inside the
// caller's transaction, including setting the quota to 0 (禁止调用) and
// overwriting an existing row; an unrelated member/org row is untouched.
func TestSetTx_UpsertsEffectiveQuota(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	scope := f.scope(testOrgID)
	now := f.now

	run := func(userID string, monthly int64, updatedBy string) {
		t.Helper()
		tx, err := f.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := personalquota.SetTx(ctx, tx, scope, userID, monthly, updatedBy, now); err != nil {
			_ = tx.Rollback()
			t.Fatalf("SetTx(%s, %d): %v", userID, monthly, err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	read := func(userID string) (monthly int64, updatedBy string, updatedAt time.Time) {
		t.Helper()
		if err := f.db.QueryRow(`SELECT monthly_pt_micro, updated_by, updated_at FROM personal_quotas WHERE org_id = $1 AND user_id = $2`,
			testOrgID, userID).Scan(&monthly, &updatedBy, &updatedAt); err != nil {
			t.Fatalf("read personal_quotas %s: %v", userID, err)
		}
		return monthly, updatedBy, updatedAt
	}

	// Insert.
	run(devUserID, 350_000_000, ownerUserID)
	if m, by, at := read(devUserID); m != 350_000_000 || by != ownerUserID || !at.Equal(now) {
		t.Fatalf("after insert = %d/%q/%v", m, by, at)
	}
	// Overwrite with an explicit 0 (禁止调用) by another admin.
	run(devUserID, 0, viewerID)
	if m, by, _ := read(devUserID); m != 0 || by != viewerID {
		t.Fatalf("after overwrite = %d/%q", m, by)
	}
	// Resolve sees the explicit 0 as source "set".
	monthly, source, err := personalquota.Resolve(ctx, f.db, scope, devUserID, 200_000_000)
	if err != nil || monthly != 0 || source != personalquota.SourceSet {
		t.Fatalf("Resolve after SetTx(0) = %d %q %v", monthly, source, err)
	}
	// An unrelated member has no row.
	var count int
	if err := f.db.QueryRow(`SELECT count(*) FROM personal_quotas WHERE org_id = $1`, testOrgID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("personal_quotas rows = %d (%v), want 1", count, err)
	}
	// A failed transaction rolls the write back.
	tx, err := f.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := personalquota.SetTx(ctx, tx, scope, viewerID, 500_000_000, ownerUserID, now); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := f.db.QueryRow(`SELECT count(*) FROM personal_quotas WHERE org_id = $1 AND user_id = $2`, testOrgID, viewerID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("rolled-back SetTx left %d rows (%v), want 0", count, err)
	}
	// SetTx on a cancelled/invalid scope surfaces the validation error.
	if err := personalquota.SetTx(ctx, f.db, tenant.Scope{}, devUserID, 1, ownerUserID, now); err == nil {
		t.Error("SetTx with empty scope returned nil error")
	}
}
