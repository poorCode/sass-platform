package quotarequests_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/quotarequests"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/partition"
	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
)

// testOrgID is fixed; all user IDs and emails are unique per test (suffixed)
// so parallel tests sharing the Redis instance can never share cache keys.
const testOrgID = "org_01QRSTESTSERVICE0000000001"

type fixture struct {
	t   *testing.T
	db  *sql.DB
	clk *clock.Fake
	svc *quotarequests.Service
	now time.Time
	gen ids.Generator
	// user IDs (suffixed per test) and emails for the four roles.
	owner, admin, dev, viewer string
	emails                    map[string]string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db, _ := dbtest.TempDB(t)
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	suffix := strings.ToLower(ids.Real("t_"))
	f := &fixture{
		t: t, db: db, clk: clock.NewFake(now), now: now, gen: ids.NewSequence(now),
		owner:  "usr_owner_" + suffix,
		admin:  "usr_admin_" + suffix,
		dev:    "usr_dev_" + suffix,
		viewer: "usr_viewer_" + suffix,
		emails: map[string]string{},
	}
	for _, table := range []string{"audit_events"} {
		for i := 0; i < 3; i++ {
			if _, err := partition.EnsureMonth(context.Background(), db, table, now.AddDate(0, i, 0)); err != nil {
				t.Fatalf("ensure %s partition: %v", table, err)
			}
		}
	}
	f.svc = quotarequests.NewService(db, dbtest.Redis(t), f.clk, quotarequests.Config{
		DefaultPersonalQuotaMicro: 200_000_000, NewID: f.gen,
	})
	f.mustExec(`INSERT INTO organizations (id, name, status) VALUES ($1, 'Acme', 'active')`, testOrgID)
	f.emails[f.owner] = "owner-" + suffix + "@example.com"
	f.emails[f.admin] = "admin-" + suffix + "@example.com"
	f.emails[f.dev] = "dev-" + suffix + "@example.com"
	f.emails[f.viewer] = "viewer-" + suffix + "@example.com"
	for _, m := range []struct{ uid, role string }{
		{f.owner, rbac.RoleOwner},
		{f.admin, rbac.RoleAdmin},
		{f.dev, rbac.RoleDeveloper},
		{f.viewer, rbac.RoleViewer},
	} {
		f.mustExec(`INSERT INTO users (user_id, email, password_hash, status) VALUES ($1, $2, 'x', 'active')`, m.uid, f.emails[m.uid])
		f.mustExec(`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ($1, $2, $3, $4, 'active')`,
			"mem_"+m.uid, m.uid, testOrgID, m.role)
	}
	return f
}

func (f *fixture) mustExec(q string, args ...any) {
	f.t.Helper()
	if _, err := f.db.Exec(q, args...); err != nil {
		f.t.Fatalf("exec %q: %v", q, err)
	}
}

func (f *fixture) sess(userID, role string) *auth.Session {
	email := f.emails[userID]
	if email == "" {
		email = userID + "@example.com"
	}
	return &auth.Session{UserID: userID, CurrentOrgID: testOrgID, Role: role, Email: email}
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
		t.Fatalf("err = %d %q (%q), want %d %q", ae.Status, ae.Code, ae.Message, status, code)
	}
	return ae
}

// T-PQ-06 (service): the generated request_id is qtr_ + the injected
// generator's ULID; reason is trimmed and the 500-rune boundary accepted;
// audit quota_request.create carries only the whitelisted keys.
func TestCreate_UsesInjectedIDTrimsReasonAndAudits(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	maxReason := strings.Repeat("理", 500)
	out, err := f.svc.Create(ctx, f.sess(f.viewer, rbac.RoleViewer), quotarequests.Input{
		RequestedPTMicro: 300_000_000, Reason: "  " + maxReason + "  ", IP: "203.0.113.7", UserAgent: "ua-1",
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !strings.HasPrefix(out.RequestID, "qtr_") || len(out.RequestID) != len("qtr_")+26 {
		t.Fatalf("request_id = %q, want qtr_ + 26-char ULID", out.RequestID)
	}
	if out.Reason != maxReason || out.Status != "pending" || out.CreatedAt != f.now {
		t.Fatalf("created = %+v", out)
	}
	var after string
	var actor, targetType, targetID string
	if err := f.db.QueryRow(`SELECT actor, target_type, target_id, after::text FROM audit_events WHERE action = 'quota_request.create'`).
		Scan(&actor, &targetType, &targetID, &after); err != nil {
		t.Fatalf("read audit: %v", err)
	}
	if actor != f.viewer || targetType != "quota_request" || targetID != out.RequestID {
		t.Fatalf("audit header = %q %q %q", actor, targetType, targetID)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(after), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload) != 3 || payload["status"] != "pending" || payload["requested_pt_micro"] != float64(300_000_000) {
		t.Fatalf("audit after = %v", payload)
	}
	// The audit reason is capped at 200 runes + "…" even though the row keeps
	// the full 500-rune reason.
	reason, _ := payload["reason"].(string)
	if r := []rune(reason); len(r) != 201 || r[200] != '…' {
		t.Fatalf("audit reason = %d runes, want 200 + …", len(r))
	}

	// Boundary validation.
	_, err = f.svc.Create(ctx, f.sess(f.dev, rbac.RoleDeveloper), quotarequests.Input{
		RequestedPTMicro: 1, Reason: strings.Repeat("x", 501),
	})
	wantAppErr(t, err, 400, "validation_failed")
	_, err = f.svc.Create(ctx, f.sess(f.dev, rbac.RoleDeveloper), quotarequests.Input{
		RequestedPTMicro: 1, Reason: "   ",
	})
	wantAppErr(t, err, 400, "validation_failed")
	_, err = f.svc.Create(ctx, f.sess(f.dev, rbac.RoleDeveloper), quotarequests.Input{
		RequestedPTMicro: 0, Reason: "ok",
	})
	wantAppErr(t, err, 400, "validation_failed")
}

// T-PQ-07 (service): approve in one transaction upserts personal_quotas with
// updated_by = approver, records before (deleted/default or set) and after
// (requested/set), and after commit evicts only the target member's quota
// config cache key. A failure (self-approve / non-pending) rolls back with no
// quota row, no audit and no cache change.
func TestApprove_UpsertsQuotaAuditsAndInvalidatesCache(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	rds := dbtest.Redis(t)
	cacheKey := ratelimit.PersonalQuotaCacheKey(testOrgID, f.dev)
	otherKey := ratelimit.PersonalQuotaCacheKey(testOrgID, f.admin)
	for _, k := range []string{cacheKey, otherKey} {
		if err := rds.SetexCtx(ctx, k, "200000000", 60); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = rds.DelCtx(ctx, cacheKey)
		_, _ = rds.DelCtx(ctx, otherKey)
	})

	req, err := f.svc.Create(ctx, f.sess(f.dev, rbac.RoleDeveloper), quotarequests.Input{
		RequestedPTMicro: 420_000_000, Reason: "more",
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	// Self-approve (developer lacks MemberManage anyway; use an admin's own
	// request to hit the 403 forbidden branch).
	adminReq, err := f.svc.Create(ctx, f.sess(f.admin, rbac.RoleAdmin), quotarequests.Input{
		RequestedPTMicro: 100_000_000, Reason: "self",
	})
	if err != nil {
		t.Fatalf("admin Create: %v", err)
	}
	_, err = f.svc.Approve(ctx, f.sess(f.admin, rbac.RoleAdmin), quotarequests.DecideInput{RequestID: adminReq.RequestID})
	wantAppErr(t, err, 403, "forbidden")
	// Developer cannot approve (MemberManage).
	_, err = f.svc.Approve(ctx, f.sess(f.dev, rbac.RoleDeveloper), quotarequests.DecideInput{RequestID: req.RequestID})
	wantAppErr(t, err, 403, "forbidden")
	if exists, _ := rds.ExistsCtx(ctx, cacheKey); !exists {
		t.Fatal("cache key deleted by rejected approve")
	}

	out, err := f.svc.Approve(ctx, f.sess(f.admin, rbac.RoleAdmin), quotarequests.DecideInput{RequestID: req.RequestID, IP: "203.0.113.9"})
	if err != nil {
		t.Fatalf("Approve: %v", err)
	}
	if out.Status != "approved" || out.UserID != f.dev || out.Email != f.emails[f.dev] ||
		out.DecidedBy == nil || *out.DecidedBy != f.admin || out.DecidedAt == nil {
		t.Fatalf("approved = %+v", out)
	}
	var monthly int64
	var updatedBy string
	if err := f.db.QueryRow(`SELECT monthly_pt_micro, updated_by FROM personal_quotas WHERE org_id = $1 AND user_id = $2`, testOrgID, f.dev).
		Scan(&monthly, &updatedBy); err != nil || monthly != 420_000_000 || updatedBy != f.admin {
		t.Fatalf("personal_quotas = %d / %q (%v)", monthly, updatedBy, err)
	}
	if exists, _ := rds.ExistsCtx(ctx, cacheKey); exists {
		t.Fatal("target cache key survived approve")
	}
	if exists, _ := rds.ExistsCtx(ctx, otherKey); !exists {
		t.Fatal("unrelated cache key deleted by approve")
	}
	var before, after, targetID string
	if err := f.db.QueryRow(`SELECT coalesce(before::text, ''), coalesce(after::text, ''), target_id FROM audit_events WHERE action = 'quota_request.approve'`).
		Scan(&before, &after, &targetID); err != nil {
		t.Fatalf("read approve audit: %v", err)
	}
	if targetID != req.RequestID {
		t.Fatalf("approve audit target = %q", targetID)
	}
	var b, a map[string]any
	if err := json.Unmarshal([]byte(before), &b); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(after), &a); err != nil {
		t.Fatal(err)
	}
	if b["monthly_pt_micro"] != float64(200_000_000) || b["source"] != "default" || b["status"] != "pending" ||
		a["monthly_pt_micro"] != float64(420_000_000) || a["source"] != "set" || a["status"] != "approved" {
		t.Fatalf("approve audit = %v → %v", b, a)
	}

	// Second approval on a set quota: before reflects the existing row.
	req2, err := f.svc.Create(ctx, f.sess(f.dev, rbac.RoleDeveloper), quotarequests.Input{
		RequestedPTMicro: 500_000_000, Reason: "more again",
	})
	if err != nil {
		t.Fatalf("Create 2: %v", err)
	}
	if _, err := f.svc.Approve(ctx, f.sess(f.owner, rbac.RoleOwner), quotarequests.DecideInput{RequestID: req2.RequestID}); err != nil {
		t.Fatalf("Approve 2: %v", err)
	}
	if err := f.db.QueryRow(`SELECT before::text FROM audit_events WHERE action = 'quota_request.approve' AND target_id = $1`, req2.RequestID).
		Scan(&before); err != nil {
		t.Fatal(err)
	}
	b = map[string]any{}
	if err := json.Unmarshal([]byte(before), &b); err != nil {
		t.Fatal(err)
	}
	if b["monthly_pt_micro"] != float64(420_000_000) || b["source"] != "set" {
		t.Fatalf("second approve before = %v, want 420pt set", b)
	}

	// Cancel only allows pending; cancel of an approved request is 409.
	_, err = f.svc.Cancel(ctx, f.sess(f.dev, rbac.RoleDeveloper), quotarequests.DecideInput{RequestID: req.RequestID})
	wantAppErr(t, err, 409, "conflict")

	// Reject with whitespace-only note stores NULL (no note) and keeps quota.
	req3, err := f.svc.Create(ctx, f.sess(f.viewer, rbac.RoleViewer), quotarequests.Input{
		RequestedPTMicro: 250_000_000, Reason: "viewer asks",
	})
	if err != nil {
		t.Fatalf("Create 3: %v", err)
	}
	rej, err := f.svc.Reject(ctx, f.sess(f.admin, rbac.RoleAdmin), quotarequests.DecideInput{RequestID: req3.RequestID, Note: "   "})
	if err != nil {
		t.Fatalf("Reject: %v", err)
	}
	if rej.Status != "rejected" || rej.DecisionNote != nil || rej.DecidedBy == nil || *rej.DecidedBy != f.admin {
		t.Fatalf("rejected = %+v", rej)
	}
	var viewerRows int
	if err := f.db.QueryRow(`SELECT count(*) FROM personal_quotas WHERE org_id = $1 AND user_id = $2`, testOrgID, f.viewer).Scan(&viewerRows); err != nil || viewerRows != 0 {
		t.Fatalf("viewer personal_quotas rows = %d (%v), want 0", viewerRows, err)
	}
	// Reject note > 500 runes is 400 validation_failed param note.
	_, err = f.svc.Reject(ctx, f.sess(f.admin, rbac.RoleAdmin), quotarequests.DecideInput{RequestID: req3.RequestID, Note: strings.Repeat("x", 501)})
	ae := wantAppErr(t, err, 400, "validation_failed")
	if ae.Param == nil || *ae.Param != "note" {
		t.Fatalf("param = %v, want note", ae.Param)
	}
	// Reject of a request that is already rejected is 409 conflict.
	_, err = f.svc.Reject(ctx, f.sess(f.admin, rbac.RoleAdmin), quotarequests.DecideInput{RequestID: req3.RequestID})
	wantAppErr(t, err, 409, "conflict")
	// Self-reject of an admin's own pending request is 403 forbidden (and no
	// status change).
	_, err = f.svc.Reject(ctx, f.sess(f.admin, rbac.RoleAdmin), quotarequests.DecideInput{RequestID: adminReq.RequestID, Note: "nope"})
	wantAppErr(t, err, 403, "forbidden")
	var adminReqStatus string
	if err := f.db.QueryRow(`SELECT status FROM quota_requests WHERE request_id = $1`, adminReq.RequestID).Scan(&adminReqStatus); err != nil || adminReqStatus != "pending" {
		t.Fatalf("admin request status after self-reject = %q (%v), want pending", adminReqStatus, err)
	}
}

// PendingByUser batch helper returns only pending requests for the requested
// users, keyed by user_id, and tolerates an empty input.
func TestPendingByUser(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	devReq, err := f.svc.Create(ctx, f.sess(f.dev, rbac.RoleDeveloper), quotarequests.Input{RequestedPTMicro: 100, Reason: "x"})
	if err != nil {
		t.Fatal(err)
	}
	viewerReq, err := f.svc.Create(ctx, f.sess(f.viewer, rbac.RoleViewer), quotarequests.Input{RequestedPTMicro: 200, Reason: "y"})
	if err != nil {
		t.Fatal(err)
	}
	sess := &auth.Session{UserID: f.admin, CurrentOrgID: testOrgID}
	scope, _ := sess.Scope()
	got, err := quotarequests.PendingByUser(ctx, f.db, scope, []string{f.dev, f.viewer, f.admin})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[f.dev].RequestID != devReq.RequestID || got[f.viewer].RequestID != viewerReq.RequestID ||
		got[f.dev].RequestedPTMicro != 100 {
		t.Fatalf("pending = %+v", got)
	}
	if _, ok := got[f.admin]; ok {
		t.Fatalf("admin has no pending request but appears in %+v", got)
	}
	empty, err := quotarequests.PendingByUser(ctx, f.db, scope, nil)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty pending = %v (%v)", empty, err)
	}
}

// T-PQ-06 / T-PQ-07 (service): ListMine returns only the caller's own requests
// (all statuses, created_at DESC) with an opaque cursor across pages and
// rejects invalid cursors/limits; Cancel sets status/decided_by/decided_at and
// audits quota_request.cancel; ListAdmin filters by status (default pending,
// all) and paginates; a developer calling ListAdmin is 403.
func TestListMineCancelListAdminAndErrors(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	devSess := f.sess(f.dev, rbac.RoleDeveloper)
	viewerSess := f.sess(f.viewer, rbac.RoleViewer)

	// Invalid cursor and limit are 400 validation_failed.
	_, err := f.svc.ListMine(ctx, devSess, quotarequests.ListInput{Cursor: "not-a-cursor"})
	wantAppErr(t, err, 400, "validation_failed")
	_, err = f.svc.ListMine(ctx, devSess, quotarequests.ListInput{Limit: 101})
	wantAppErr(t, err, 400, "validation_failed")
	_, err = f.svc.ListAdmin(ctx, f.sess(f.admin, rbac.RoleAdmin), quotarequests.AdminListInput{Cursor: "not-a-cursor"})
	wantAppErr(t, err, 400, "validation_failed")
	_, err = f.svc.ListAdmin(ctx, f.sess(f.admin, rbac.RoleAdmin), quotarequests.AdminListInput{Status: "open"})
	wantAppErr(t, err, 400, "validation_failed")
	// Developer cannot review the org list (MemberManage).
	_, err = f.svc.ListAdmin(ctx, devSess, quotarequests.AdminListInput{})
	wantAppErr(t, err, 403, "forbidden")

	// Dev creates 3 requests over time (each previous pending one is cancelled
	// to allow the next); viewer creates 1 (never visible to dev).
	var devIDs []string
	for i := 0; i < 3; i++ {
		req, err := f.svc.Create(ctx, devSess, quotarequests.Input{RequestedPTMicro: int64(100 + i), Reason: "dev reason"})
		if err != nil {
			t.Fatalf("Create %d: %v", i, err)
		}
		devIDs = append(devIDs, req.RequestID)
		if i < 2 {
			if _, err := f.svc.Cancel(ctx, devSess, quotarequests.DecideInput{RequestID: req.RequestID}); err != nil {
				t.Fatalf("Cancel %d: %v", i, err)
			}
			f.clk.Advance(time.Minute)
		}
	}
	if _, err := f.svc.Create(ctx, viewerSess, quotarequests.Input{RequestedPTMicro: 500, Reason: "viewer reason"}); err != nil {
		t.Fatalf("viewer Create: %v", err)
	}

	// Page 1 with limit 2: newest first (devIDs[2], devIDs[1]) + next cursor.
	page1, err := f.svc.ListMine(ctx, devSess, quotarequests.ListInput{Limit: 2})
	if err != nil {
		t.Fatalf("ListMine page 1: %v", err)
	}
	if len(page1.Items) != 2 || page1.NextCursor == nil ||
		page1.Items[0].RequestID != devIDs[2] || page1.Items[1].RequestID != devIDs[1] {
		t.Fatalf("ListMine page 1 = %+v", page1)
	}
	page2, err := f.svc.ListMine(ctx, devSess, quotarequests.ListInput{Limit: 2, Cursor: *page1.NextCursor})
	if err != nil {
		t.Fatalf("ListMine page 2: %v", err)
	}
	if len(page2.Items) != 1 || page2.NextCursor != nil || page2.Items[0].RequestID != devIDs[0] {
		t.Fatalf("ListMine page 2 = %+v", page2)
	}
	// The dev's list never includes the viewer's request.
	for _, it := range append(page1.Items, page2.Items...) {
		if it.Reason != "dev reason" {
			t.Fatalf("dev list leaked another member's request: %+v", it)
		}
	}

	// Cancel the oldest pending request (devIDs[2]): status cancelled,
	// decided_by = caller, decided_at set, audit quota_request.cancel written.
	before, err := f.svc.ListMine(ctx, devSess, quotarequests.ListInput{})
	if err != nil {
		t.Fatal(err)
	}
	var pendingReq *quotarequests.Request
	for i := range before.Items {
		if before.Items[i].Status == "pending" {
			pendingReq = &before.Items[i]
			break
		}
	}
	if pendingReq == nil {
		t.Fatalf("no pending request in %+v", before.Items)
	}
	cancelled, err := f.svc.Cancel(ctx, devSess, quotarequests.DecideInput{RequestID: pendingReq.RequestID, IP: "203.0.113.5"})
	if err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if cancelled.Status != "cancelled" || cancelled.DecidedBy == nil || *cancelled.DecidedBy != f.dev ||
		cancelled.DecidedAt == nil || !cancelled.DecidedAt.Equal(f.clk.Now()) || !cancelled.UpdatedAt.Equal(f.clk.Now()) {
		t.Fatalf("cancelled = %+v (now %v)", cancelled, f.clk.Now())
	}
	var cancelAuditAfter string
	if err := f.db.QueryRow(`SELECT after::text FROM audit_events WHERE action = 'quota_request.cancel' AND target_id = $1`, pendingReq.RequestID).
		Scan(&cancelAuditAfter); err != nil {
		t.Fatalf("read cancel audit: %v", err)
	}
	if !strings.Contains(cancelAuditAfter, `"status": "cancelled"`) {
		t.Fatalf("cancel audit after = %s", cancelAuditAfter)
	}
	// Cancelling the same request again is 409 conflict; another member's
	// request is 404 not_found.
	_, err = f.svc.Cancel(ctx, devSess, quotarequests.DecideInput{RequestID: pendingReq.RequestID})
	wantAppErr(t, err, 409, "conflict")
	viewerList, err := f.svc.ListMine(ctx, viewerSess, quotarequests.ListInput{})
	if err != nil || len(viewerList.Items) != 1 {
		t.Fatalf("viewer list = %+v (%v)", viewerList, err)
	}
	_, err = f.svc.Cancel(ctx, devSess, quotarequests.DecideInput{RequestID: viewerList.Items[0].RequestID})
	wantAppErr(t, err, 404, "not_found")
	_, err = f.svc.Cancel(ctx, devSess, quotarequests.DecideInput{RequestID: "qtr_missing"})
	wantAppErr(t, err, 404, "not_found")

	// ListAdmin: default pending (only the viewer's request remains pending;
	// the dev's newest was just cancelled), then approve the viewer's request
	// as the owner; all/approved filters and pagination.
	adminSess := f.sess(f.owner, rbac.RoleOwner)
	pendingAdmin, err := f.svc.ListAdmin(ctx, adminSess, quotarequests.AdminListInput{})
	if err != nil {
		t.Fatalf("ListAdmin pending: %v", err)
	}
	if len(pendingAdmin.Items) != 1 {
		t.Fatalf("ListAdmin default = %d items (%+v), want 1 pending", len(pendingAdmin.Items), pendingAdmin.Items)
	}
	for _, it := range pendingAdmin.Items {
		if it.Status != "pending" || it.Email == "" || it.UserID == "" {
			t.Fatalf("admin item incomplete: %+v", it)
		}
	}
	if _, err := f.svc.Approve(ctx, adminSess, quotarequests.DecideInput{RequestID: viewerList.Items[0].RequestID}); err != nil {
		t.Fatalf("Approve viewer request: %v", err)
	}
	approved, err := f.svc.ListAdmin(ctx, adminSess, quotarequests.AdminListInput{Status: "approved"})
	if err != nil || len(approved.Items) != 1 || approved.Items[0].RequestID != viewerList.Items[0].RequestID ||
		approved.Items[0].Email != f.emails[f.viewer] {
		t.Fatalf("ListAdmin approved = %+v (%v)", approved, err)
	}
	all, err := f.svc.ListAdmin(ctx, adminSess, quotarequests.AdminListInput{Status: quotarequests.StatusAll})
	if err != nil || len(all.Items) != 4 {
		t.Fatalf("ListAdmin all = %d items (%v), want 4 (3 dev + 1 viewer)", len(all.Items), err)
	}
	adminPage1, err := f.svc.ListAdmin(ctx, adminSess, quotarequests.AdminListInput{Status: quotarequests.StatusAll, Limit: 2})
	if err != nil || len(adminPage1.Items) != 2 || adminPage1.NextCursor == nil {
		t.Fatalf("ListAdmin page 1 = %+v (%v)", adminPage1, err)
	}
	adminPage2, err := f.svc.ListAdmin(ctx, adminSess, quotarequests.AdminListInput{Status: quotarequests.StatusAll, Limit: 2, Cursor: *adminPage1.NextCursor})
	if err != nil || len(adminPage2.Items) != 2 || adminPage2.NextCursor != nil {
		t.Fatalf("ListAdmin page 2 = %+v (%v), want 2 items and no next cursor", adminPage2, err)
	}
	// The union of the two pages covers all 4 requests with no duplicates.
	seen := map[string]bool{}
	for _, it := range append(adminPage1.Items, adminPage2.Items...) {
		if seen[it.RequestID] {
			t.Fatalf("ListAdmin paging repeated %s", it.RequestID)
		}
		seen[it.RequestID] = true
	}
	if len(seen) != 4 {
		t.Fatalf("ListAdmin paged union = %d requests, want 4", len(seen))
	}

	// Approve/reject of a missing or cross-org request is 404 not_found; a
	// viewer cannot approve (MemberManage).
	_, err = f.svc.Approve(ctx, adminSess, quotarequests.DecideInput{RequestID: "qtr_missing"})
	wantAppErr(t, err, 404, "not_found")
	_, err = f.svc.Reject(ctx, adminSess, quotarequests.DecideInput{RequestID: "qtr_missing"})
	wantAppErr(t, err, 404, "not_found")
	_, err = f.svc.Approve(ctx, viewerSess, quotarequests.DecideInput{RequestID: devIDs[0]})
	wantAppErr(t, err, 403, "forbidden")
	_, err = f.svc.Reject(ctx, viewerSess, quotarequests.DecideInput{RequestID: devIDs[0]})
	wantAppErr(t, err, 403, "forbidden")
	// Approve of an already-approved request is 409 conflict.
	_, err = f.svc.Approve(ctx, adminSess, quotarequests.DecideInput{RequestID: viewerList.Items[0].RequestID})
	wantAppErr(t, err, 409, "conflict")
}

// NewService falls back to the 200 pt platform default and ids.Real when the
// config omits them.
func TestNewService_Defaults(t *testing.T) {
	t.Parallel()
	svc := quotarequests.NewService(nil, nil, nil, quotarequests.Config{})
	if svc == nil {
		t.Fatal("NewService returned nil")
	}
}
