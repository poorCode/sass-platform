package org_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/org"
	"github.com/poorCode/sass-platform/backend/console-api/internal/personalquota"
	"github.com/poorCode/sass-platform/backend/internal/apikey"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/partition"
	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
)

// seedCost inserts a usage_costs ledger row at the fixture clock's month.
func (f *fixture) seedCost(requestID, userID string, at time.Time, ptMicro int64) {
	f.t.Helper()
	if _, err := partition.EnsureMonth(context.Background(), f.db, "usage_costs", at); err != nil {
		f.t.Fatalf("ensure usage_costs partition: %v", err)
	}
	f.mustExec(`INSERT INTO usage_costs
		(request_id, event_time, org_id, project_id, api_key_id, user_id, model_id, model_name,
		 list_cost_micro, multiplier_micro, pt_micro)
		VALUES ($1, $2, $3, 'prj_q', 'pky_q', $4, 'mdl_gpt', 'gpt-x', $5, 1000000, $5)`,
		requestID, at.UTC(), testOrgID, userID, ptMicro)
}

// T-PQ-07 (service): PATCH /members/:id/personal-quota upserts the quota row
// with updated_by, writes the whitelisted personal_quota.update audit in the
// same transaction and invalidates the member's config cache key after commit.
// A same-value write is still an explicit set (source "set"); before reflects
// the previous effective quota (default when no row existed).
func TestPatchMemberPersonalQuota_SetsRowAuditAndInvalidatesCache(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	// Per-test member IDs keep the shared-Redis personal quota cache keys
	// unique across parallel tests (testOrgID is shared).
	adminMemID := "mem_admin_" + f.suffix
	devMemID := "mem_dev_" + f.suffix
	adminUserID := f.addMember(adminMemID, "admin-"+f.suffix+"@example.com", rbac.RoleAdmin)
	devUserID := f.addMember(devMemID, "dev-"+f.suffix+"@example.com", rbac.RoleDeveloper)
	f.addMember("mem_viewer_"+f.suffix, "viewer-"+f.suffix+"@example.com", rbac.RoleViewer)
	rds := dbtest.Redis(t)
	devKey := apikey.PersonalQuotaCacheKey(testOrgID, devUserID)
	otherKey := apikey.PersonalQuotaCacheKey(testOrgID, adminUserID)
	if err := rds.SetexCtx(context.Background(), devKey, "200000000", 60); err != nil {
		t.Fatal(err)
	}
	if err := rds.SetexCtx(context.Background(), otherKey, "200000000", 60); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = rds.DelCtx(context.Background(), devKey)
		_, _ = rds.DelCtx(context.Background(), otherKey)
	})
	ctx := context.Background()

	m, err := f.svc.PatchMemberPersonalQuota(ctx, f.sess(adminUserID, rbac.RoleAdmin), org.PatchPersonalQuotaInput{
		MemberID: devMemID, MonthlyPTMicro: 300_000_000, IP: "203.0.113.10", UserAgent: "ua-1",
	})
	if err != nil {
		t.Fatalf("PatchMemberPersonalQuota: %v", err)
	}
	if m.ID != devMemID || m.UserID != devUserID || m.PersonalQuota == nil ||
		m.PersonalQuota.MonthlyPTMicro != 300_000_000 || m.PersonalQuota.Source != "set" {
		t.Fatalf("member = %+v (quota %+v)", m, m.PersonalQuota)
	}
	var monthly int64
	var updatedBy string
	if err := f.db.QueryRow(`SELECT monthly_pt_micro, updated_by FROM personal_quotas WHERE org_id = $1 AND user_id = $2`, testOrgID, devUserID).
		Scan(&monthly, &updatedBy); err != nil || monthly != 300_000_000 || updatedBy != adminUserID {
		t.Fatalf("personal_quotas row = %d / %q (%v), want 300000000 / %q", monthly, updatedBy, err, adminUserID)
	}
	ev := f.lastAudit(testOrgID, "personal_quota.update")
	if ev.Actor != adminUserID || ev.TargetType != "member" || ev.TargetID != devMemID || ev.IP != "203.0.113.10" {
		t.Fatalf("audit = %+v", ev)
	}
	if ev.Before["monthly_pt_micro"] != float64(200_000_000) || ev.Before["source"] != "default" ||
		ev.After["monthly_pt_micro"] != float64(300_000_000) || ev.After["source"] != "set" {
		t.Fatalf("audit before/after = %v / %v", ev.Before, ev.After)
	}
	if cb, _ := json.Marshal(ev.Before); strings.Contains(string(cb), "user_id") || len(ev.Before) != 2 || len(ev.After) != 2 {
		t.Fatalf("audit whitelist violated: before=%s after=%v", cb, ev.After)
	}
	if ok, _ := rds.ExistsCtx(ctx, devKey); ok {
		t.Fatal("target member's personal quota cache key survived")
	}
	if ok, _ := rds.ExistsCtx(ctx, otherKey); !ok {
		t.Fatal("unrelated member's personal quota cache key deleted")
	}

	// Used pt in the response comes from the current month's ledger.
	f.seedCost("req_org_1", devUserID, f.now.Add(-time.Hour), 12_000_000)
	m, err = f.svc.PatchMemberPersonalQuota(ctx, f.sess(ownerUserID, rbac.RoleOwner), org.PatchPersonalQuotaInput{
		MemberID: devMemID, MonthlyPTMicro: 0,
	})
	if err != nil {
		t.Fatalf("owner zero quota: %v", err)
	}
	if m.PersonalQuota == nil || m.PersonalQuota.MonthlyPTMicro != 0 || m.PersonalQuota.UsedPTMicro != 12_000_000 ||
		m.PersonalQuota.Source != "set" {
		t.Fatalf("zero quota member = %+v", m.PersonalQuota)
	}
	// Both writes share the fake clock's created_at, so assert on the set of
	// before/after pairs: default 200 pt → 300 pt set, then 300 pt set → 0 set.
	var updateRows []auditRow
	for _, row := range f.auditRows(testOrgID) {
		if row.Action == "personal_quota.update" {
			updateRows = append(updateRows, row)
		}
	}
	if len(updateRows) != 2 {
		t.Fatalf("personal_quota.update rows = %d (%+v), want 2", len(updateRows), updateRows)
	}
	foundFirst, foundSecond := false, false
	for _, row := range updateRows {
		if row.Before["monthly_pt_micro"] == float64(200_000_000) && row.Before["source"] == "default" &&
			row.After["monthly_pt_micro"] == float64(300_000_000) && row.After["source"] == "set" {
			foundFirst = true
		}
		if row.Before["monthly_pt_micro"] == float64(300_000_000) && row.Before["source"] == "set" &&
			row.After["monthly_pt_micro"] == float64(0) && row.After["source"] == "set" {
			foundSecond = true
		}
		if len(row.Before) != 2 || len(row.After) != 2 {
			t.Fatalf("audit payload keys = %v / %v, want only monthly_pt_micro+source", row.Before, row.After)
		}
	}
	if !foundFirst || !foundSecond {
		t.Fatalf("audit pairs = %+v, want default→300 set and 300 set→0 set", updateRows)
	}
}

func TestPatchMemberPersonalQuota_ForbiddenNotFoundAndValidation(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	devMemID := "mem_dev_" + f.suffix
	devID := f.addMember(devMemID, "dev-"+f.suffix+"@example.com", rbac.RoleDeveloper)
	viewerID := f.addMember("mem_viewer_"+f.suffix, "viewer-"+f.suffix+"@example.com", rbac.RoleViewer)
	otherMemID := "mem_other_" + f.suffix
	otherUserID := "usr_other_" + f.suffix
	f.addUser(otherUserID, "other-"+f.suffix+"@example.com", testPW, nil)
	f.addMembership(otherMemID, otherUserID, otherOrgID, rbac.RoleOwner)
	// Removed member in the same org.
	removedMemID := "mem_removed_" + f.suffix
	removedUserID := "usr_removed_" + f.suffix
	f.addUser(removedUserID, "removed-"+f.suffix+"@example.com", testPW, nil)
	f.mustExec(`INSERT INTO memberships (mem_id, user_id, org_id, role, status, deleted_at) VALUES ($1, $2, $3, 'developer', 'removed', $4)`,
		removedMemID, removedUserID, testOrgID, f.now)
	ctx := context.Background()

	// Developer and viewer are forbidden (live role check).
	for _, tc := range []struct {
		user, role string
	}{{devID, rbac.RoleDeveloper}, {viewerID, rbac.RoleViewer}} {
		_, err := f.svc.PatchMemberPersonalQuota(ctx, f.sess(tc.user, tc.role), org.PatchPersonalQuotaInput{MemberID: devMemID, MonthlyPTMicro: 1})
		wantAppErr(t, err, 403, "forbidden")
	}
	// Negative value -> 400 validation_failed param monthly_pt_micro.
	_, err := f.svc.PatchMemberPersonalQuota(ctx, f.sess(ownerUserID, rbac.RoleOwner), org.PatchPersonalQuotaInput{MemberID: devMemID, MonthlyPTMicro: -1})
	appErr := wantAppErr(t, err, 400, "validation_failed")
	if appErr.Param == nil || *appErr.Param != "monthly_pt_micro" {
		t.Fatalf("negative param = %v", err)
	}
	// Cross-org, missing and removed members -> 404 not_found.
	for _, memID := range []string{otherMemID, "mem_missing", removedMemID} {
		_, err := f.svc.PatchMemberPersonalQuota(ctx, f.sess(ownerUserID, rbac.RoleOwner), org.PatchPersonalQuotaInput{MemberID: memID, MonthlyPTMicro: 1})
		wantAppErr(t, err, 404, "not_found")
	}
	var rows int
	if err := f.db.QueryRow(`SELECT count(*) FROM personal_quotas`).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("personal_quotas rows after failures = %d (%v), want 0", rows, err)
	}
}

// T-PQ-06/07 (service): GET-equivalent view resolution — default vs set,
// month boundary [start, end), exhausted incl. 0 quota, KPI.
func TestPersonalQuotaResolveAndUsedPTSemantics(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	devUserID := f.addMember("mem_dev_"+f.suffix, "dev-"+f.suffix+"@example.com", rbac.RoleDeveloper)
	scope, err := f.sess(devUserID, rbac.RoleDeveloper).Scope()
	if err != nil {
		t.Fatal(err)
	}
	start, end := ratelimit.MonthBounds(f.now)
	// Only in-month rows count; a row at end (next month) or before start does not.
	f.seedCost("req_q_start", devUserID, start, 1_000_000)
	f.seedCost("req_q_mid", devUserID, f.now, 2_500_000)
	f.seedCost("req_q_before", devUserID, start.Add(-time.Second), 9_000_000)
	if _, err := partition.EnsureMonth(context.Background(), f.db, "usage_costs", end); err != nil {
		t.Fatal(err)
	}
	f.mustExec(`INSERT INTO usage_costs
		(request_id, event_time, org_id, project_id, api_key_id, user_id, model_id, model_name,
		 list_cost_micro, multiplier_micro, pt_micro)
		VALUES ('req_q_after', $1, $2, 'prj_q', 'pky_q', $3, 'mdl_gpt', 'gpt-x', 1, 1000000, 7000000)`,
		end.UTC(), testOrgID, devUserID)

	used, err := personalquota.UsedPT(context.Background(), f.db, scope, devUserID, start, end)
	if err != nil || used != 3_500_000 {
		t.Fatalf("UsedPT = %d (%v), want 3500000", used, err)
	}
	monthly, source, err := personalquota.Resolve(context.Background(), f.db, scope, devUserID, 0)
	if err != nil || monthly != 200_000_000 || source != "default" {
		t.Fatalf("Resolve default = %d/%s (%v), want 200000000/default", monthly, source, err)
	}
	f.mustExec(`INSERT INTO personal_quotas (org_id, user_id, monthly_pt_micro, updated_by) VALUES ($1, $2, 0, 'usr_admin')`, testOrgID, devUserID)
	monthly, source, err = personalquota.Resolve(context.Background(), f.db, scope, devUserID, 0)
	if err != nil || monthly != 0 || source != "set" {
		t.Fatalf("Resolve zero row = %d/%s (%v), want 0/set", monthly, source, err)
	}
}
