package projects_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/projects"
	"github.com/poorCode/sass-platform/backend/internal/apikey"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/pagination"
	"github.com/poorCode/sass-platform/backend/internal/partition"
	"github.com/poorCode/sass-platform/backend/internal/password"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

const (
	testOrgID   = "org_01PROJECTTESTSERVICE0000001"
	otherOrgID  = "org_01PROJECTTESTSERVICE0000002"
	ownerUserID = "usr_owner01"
	testPW      = "correct-horse-battery"
)

type fixture struct {
	t      *testing.T
	db     *sql.DB
	rds    *redis.Redis
	clk    *clock.Fake
	svc    *projects.Service
	now    time.Time
	suffix string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db, _ := dbtest.TempDB(t)
	rds := dbtest.Redis(t)
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	seedAuditPartitions(t, db, now)
	f := &fixture{
		t:      t,
		db:     db,
		rds:    rds,
		clk:    clock.NewFake(now),
		now:    now,
		suffix: strings.ToLower(ids.Real("t_")),
	}
	f.svc = projects.NewService(db, rds, f.clk)
	f.mustExec(`INSERT INTO organizations (id, name, status, created_at) VALUES ($1, 'Acme', 'active', $2), ($3, 'Other', 'active', $2)`,
		testOrgID, now, otherOrgID)
	f.addUser(ownerUserID, "owner-"+f.suffix+"@example.com", testPW)
	f.addMembership("mem_owner", ownerUserID, testOrgID, rbac.RoleOwner)
	return f
}

func (f *fixture) mustExec(q string, args ...any) {
	f.t.Helper()
	if _, err := f.db.Exec(q, args...); err != nil {
		f.t.Fatalf("exec %q: %v", q, err)
	}
}

func (f *fixture) addUser(userID, email, pw string) {
	f.t.Helper()
	hash, err := password.Hash(pw)
	if err != nil {
		f.t.Fatal(err)
	}
	f.mustExec(`INSERT INTO users (user_id, email, password_hash, status) VALUES ($1, $2, $3, 'active')`, userID, email, hash)
}

func (f *fixture) addMembership(memID, userID, orgID, role string) {
	f.t.Helper()
	f.mustExec(`INSERT INTO memberships (mem_id, user_id, org_id, role, status, joined_at) VALUES ($1, $2, $3, $4, 'active', $5)`,
		memID, userID, orgID, role, f.now)
}

func (f *fixture) addMember(memID, email, role string) string {
	f.t.Helper()
	userID := "usr_" + memID
	f.addUser(userID, email, testPW)
	f.addMembership(memID, userID, testOrgID, role)
	return userID
}

func (f *fixture) sess(userID string) *auth.Session {
	return &auth.Session{UserID: userID, CurrentOrgID: testOrgID, Role: rbac.RoleOwner}
}

func (f *fixture) seedProject(id, orgID, name, status string, createdAt time.Time) {
	f.t.Helper()
	var archivedAt any
	if status == "archived" {
		archivedAt = createdAt.Add(time.Hour)
	}
	f.mustExec(`INSERT INTO projects (id, org_id, name, status, created_at, updated_at, archived_at) VALUES ($1, $2, $3, $4, $5, $5, $6)`,
		id, orgID, name, status, createdAt, archivedAt)
}

// seedKey inserts an api_key row and primes its gateway auth-cache entry.
func (f *fixture) seedKey(keyID, projectID, status string) (hash string) {
	f.t.Helper()
	_, hash, _ = apikey.Generate()
	f.mustExec(`INSERT INTO api_keys (key_id, org_id, project_id, name, key_hash, last4, status, created_by, created_at, updated_at)
		VALUES ($1, $2, $3, 'k-'||$1, $4, 'abcd', $5, $6, $7, $7)`,
		keyID, testOrgID, projectID, hash, status, ownerUserID, f.now)
	f.primeAuthCache(hash)
	return hash
}

func (f *fixture) primeAuthCache(hash string) {
	f.t.Helper()
	if err := f.rds.SetexCtx(context.Background(), apikey.AuthCacheKey(hash), "cached", 60); err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { _, _ = f.rds.DelCtx(context.Background(), apikey.AuthCacheKey(hash)) })
}

func (f *fixture) cacheExists(hash string) bool {
	f.t.Helper()
	ok, err := f.rds.ExistsCtx(context.Background(), apikey.AuthCacheKey(hash))
	if err != nil {
		f.t.Fatal(err)
	}
	return ok
}

func wantAppErr(t *testing.T, err error, status int, code string) *apperror.Error {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error %d %s, got nil", status, code)
	}
	var appErr *apperror.Error
	if !errors.As(err, &appErr) {
		t.Fatalf("err = %v (%T), want *apperror.Error", err, err)
	}
	if appErr.Status != status || appErr.Code != code {
		t.Fatalf("err = %d %q (%q), want %d %q", appErr.Status, appErr.Code, appErr.Message, status, code)
	}
	return appErr
}

type auditRow struct {
	Action     string
	Actor      string
	TargetType string
	TargetID   string
	Before     map[string]any
	After      map[string]any
	IP         string
	UserAgent  string
}

func (f *fixture) auditRows(orgID string) []auditRow {
	f.t.Helper()
	rows, err := f.db.Query(`SELECT action, actor, target_type, target_id, before, after, coalesce(ip, ''), coalesce(user_agent, '')
		FROM audit_events WHERE org_id = $1 ORDER BY created_at ASC`, orgID)
	if err != nil {
		f.t.Fatalf("query audit: %v", err)
	}
	defer rows.Close()
	var out []auditRow
	for rows.Next() {
		var r auditRow
		var before, after sql.NullString
		if err := rows.Scan(&r.Action, &r.Actor, &r.TargetType, &r.TargetID, &before, &after, &r.IP, &r.UserAgent); err != nil {
			f.t.Fatal(err)
		}
		if before.Valid {
			if err := json.Unmarshal([]byte(before.String), &r.Before); err != nil {
				f.t.Fatal(err)
			}
		}
		if after.Valid {
			if err := json.Unmarshal([]byte(after.String), &r.After); err != nil {
				f.t.Fatal(err)
			}
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		f.t.Fatal(err)
	}
	return out
}

func (f *fixture) lastAudit(orgID, action string) auditRow {
	f.t.Helper()
	rows := f.auditRows(orgID)
	for i := len(rows) - 1; i >= 0; i-- {
		if rows[i].Action == action {
			return rows[i]
		}
	}
	f.t.Fatalf("no audit event %q in %+v", action, rows)
	return auditRow{}
}

// T-ISO-04/RBAC: create requires ProjectManage (Owner/Admin); name validated.
func TestCreateProject_PermissionsValidationAndAudit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	adminID := f.addMember("mem_admin", "admin-"+f.suffix+"@example.com", rbac.RoleAdmin)
	devID := f.addMember("mem_dev", "dev-"+f.suffix+"@example.com", rbac.RoleDeveloper)
	viewerID := f.addMember("mem_viewer", "viewer-"+f.suffix+"@example.com", rbac.RoleViewer)
	ctx := context.Background()

	for _, uid := range []string{devID, viewerID} {
		_, err := f.svc.CreateProject(ctx, f.sess(uid), projects.CreateInput{Name: "nope"})
		wantAppErr(t, err, 403, "forbidden")
	}
	_, err := f.svc.CreateProject(ctx, f.sess(ownerUserID), projects.CreateInput{Name: "   "})
	if e := wantAppErr(t, err, 400, "validation_failed"); e.Param == nil || *e.Param != "name" {
		t.Fatalf("empty name param = %v", e.Param)
	}

	out, err := f.svc.CreateProject(ctx, f.sess(adminID), projects.CreateInput{Name: "  default  ", IP: "203.0.113.9", UserAgent: "ua-proj"})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	if !strings.HasPrefix(out.ID, "prj_") || len(out.ID) != 30 {
		t.Errorf("project id = %q, want prj_ + 26-char ULID", out.ID)
	}
	if out.Name != "default" || out.Status != "active" || !out.CreatedAt.Equal(f.now) || !out.UpdatedAt.Equal(f.now) || out.ArchivedAt != nil {
		t.Fatalf("project = %+v", out)
	}
	ev := f.lastAudit(testOrgID, "project.created")
	if ev.Actor != adminID || ev.TargetType != "project" || ev.TargetID != out.ID || ev.IP != "203.0.113.9" || ev.UserAgent != "ua-proj" {
		t.Fatalf("audit = %+v", ev)
	}
	if ev.After["name"] != "default" || ev.After["status"] != "active" || len(ev.After) != 2 || len(ev.Before) != 0 {
		t.Fatalf("audit after=%v before=%v", ev.After, ev.Before)
	}

	// Duplicate name among non-deleted projects in the same org -> 409 conflict.
	_, err = f.svc.CreateProject(ctx, f.sess(ownerUserID), projects.CreateInput{Name: "default"})
	wantAppErr(t, err, 409, "conflict")

	// Same name in another org is fine; a deleted project frees the name.
	f.seedProject("prj_other_1", otherOrgID, "default", "active", f.now)
	if _, err := f.svc.CreateProject(ctx, f.sess(ownerUserID), projects.CreateInput{Name: "default"}); err == nil {
		t.Fatal("duplicate created in same org")
	}
	f.mustExec(`UPDATE projects SET deleted_at = $1, status = 'deleted' WHERE id = $2`, f.now, out.ID)
	if _, err := f.svc.CreateProject(ctx, f.sess(ownerUserID), projects.CreateInput{Name: "default"}); err != nil {
		t.Fatalf("re-create after delete: %v", err)
	}
}

func TestListAndGetProject_CursorCrossOrgAndDeletedHidden(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	for i, name := range []string{"one", "two", "three"} {
		f.seedProject("prj_"+name, testOrgID, name, "active", f.now.Add(time.Duration(i)*time.Minute))
	}
	f.mustExec(`UPDATE projects SET archived_at = $1, status = 'archived' WHERE id = 'prj_two'`, f.now)
	f.seedProject("prj_deleted", testOrgID, "gone", "active", f.now.Add(10*time.Minute))
	f.mustExec(`UPDATE projects SET deleted_at = $1, status = 'deleted' WHERE id = 'prj_deleted'`, f.now)
	f.seedProject("prj_other", otherOrgID, "other", "active", f.now)

	// Viewer can read.
	viewerID := f.addMember("mem_viewer", "viewer-"+f.suffix+"@example.com", rbac.RoleViewer)
	page, err := f.svc.ListProjects(ctx, f.sess(viewerID), projects.ListInput{})
	if err != nil {
		t.Fatalf("ListProjects: %v", err)
	}
	if len(page.Items) != 3 || page.Items[0].ID != "prj_three" || page.Items[1].ID != "prj_two" || page.Items[2].ID != "prj_one" {
		t.Fatalf("items = %+v", page.Items)
	}
	if page.Items[1].Status != "archived" || page.Items[1].ArchivedAt == nil || !page.Items[1].ArchivedAt.Equal(f.now) {
		t.Fatalf("archived item = %+v", page.Items[1])
	}
	if page.NextCursor != nil {
		t.Errorf("next_cursor = %v, want nil", *page.NextCursor)
	}

	// Pagination: limit 2 then follow cursor.
	p1, err := f.svc.ListProjects(ctx, f.sess(ownerUserID), projects.ListInput{Limit: 2})
	if err != nil || len(p1.Items) != 2 || p1.NextCursor == nil {
		t.Fatalf("page1 = %+v err=%v", p1, err)
	}
	p2, err := f.svc.ListProjects(ctx, f.sess(ownerUserID), projects.ListInput{Limit: 2, Cursor: *p1.NextCursor})
	if err != nil || len(p2.Items) != 1 || p2.Items[0].ID != "prj_one" || p2.NextCursor != nil {
		t.Fatalf("page2 = %+v err=%v", p2, err)
	}
	_, err = f.svc.ListProjects(ctx, f.sess(ownerUserID), projects.ListInput{Limit: 101})
	if e := wantAppErr(t, err, 400, "validation_failed"); e.Param == nil || *e.Param != "limit" {
		t.Fatalf("limit param = %v", e.Param)
	}
	_, err = f.svc.ListProjects(ctx, f.sess(ownerUserID), projects.ListInput{Cursor: pagination.EncodeCursor("garbage")})
	if e := wantAppErr(t, err, 400, "validation_failed"); e.Param == nil || *e.Param != "cursor" {
		t.Fatalf("cursor param = %v", e.Param)
	}

	// GetProject: found within org; another org's id is 404 not_found.
	got, err := f.svc.GetProject(ctx, f.sess(ownerUserID), "prj_two")
	if err != nil || got.ID != "prj_two" || got.Status != "archived" {
		t.Fatalf("GetProject = %+v %v", got, err)
	}
	_, err = f.svc.GetProject(ctx, f.sess(ownerUserID), "prj_other")
	wantAppErr(t, err, 404, "not_found")
	_, err = f.svc.GetProject(ctx, f.sess(ownerUserID), "prj_deleted")
	wantAppErr(t, err, 404, "not_found")
}

func TestListProjects_QSubstringCaseInsensitiveAndEscaped(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	for i, name := range []string{"Prod-API", "prod-ml", "Staging 100%", "staging_100x", `back\slash`} {
		f.seedProject("prj_q_"+string(rune('a'+i)), testOrgID, name, "active", f.now.Add(time.Duration(i)*time.Minute))
	}
	f.seedProject("prj_q_other", otherOrgID, "Prod-Other", "active", f.now)
	sess := f.sess(ownerUserID)

	// Case-insensitive substring, newest first, cross-org excluded.
	page, err := f.svc.ListProjects(ctx, sess, projects.ListInput{Q: "  PROD "})
	if err != nil {
		t.Fatalf("ListProjects(q=PROD): %v", err)
	}
	if len(page.Items) != 2 || page.Items[0].Name != "prod-ml" || page.Items[1].Name != "Prod-API" || page.NextCursor != nil {
		t.Fatalf("q=PROD items = %+v", page.Items)
	}
	// Wildcards match literally: % and _ do not expand.
	page, err = f.svc.ListProjects(ctx, sess, projects.ListInput{Q: "100%"})
	if err != nil || len(page.Items) != 1 || page.Items[0].Name != "Staging 100%" {
		t.Fatalf("q=100%% items = %+v err=%v", page, err)
	}
	page, err = f.svc.ListProjects(ctx, sess, projects.ListInput{Q: "staging_1"})
	if err != nil || len(page.Items) != 1 || page.Items[0].Name != "staging_100x" {
		t.Fatalf("q=staging_1 items = %+v err=%v", page, err)
	}
	page, err = f.svc.ListProjects(ctx, sess, projects.ListInput{Q: `BACK\SLASH`})
	if err != nil || len(page.Items) != 1 || page.Items[0].Name != `back\slash` {
		t.Fatalf("q=back\\slash items = %+v err=%v", page, err)
	}
	// Search composes with cursor pagination: each matching page is stable.
	page, err = f.svc.ListProjects(ctx, sess, projects.ListInput{Q: "prod", Limit: 1})
	if err != nil || len(page.Items) != 1 || page.NextCursor == nil || page.Items[0].Name != "prod-ml" {
		t.Fatalf("q=prod page1 = %+v err=%v", page, err)
	}
	page, err = f.svc.ListProjects(ctx, sess, projects.ListInput{Q: "prod", Limit: 1, Cursor: *page.NextCursor})
	if err != nil || len(page.Items) != 1 || page.Items[0].Name != "Prod-API" || page.NextCursor != nil {
		t.Fatalf("q=prod page2 = %+v err=%v", page, err)
	}
	// Whitespace-only q matches everything; unknown q matches nothing.
	page, err = f.svc.ListProjects(ctx, sess, projects.ListInput{Q: "   "})
	if err != nil || len(page.Items) != 5 {
		t.Fatalf("blank q = %+v err=%v", page, err)
	}
	page, err = f.svc.ListProjects(ctx, sess, projects.ListInput{Q: "no-such-project"})
	if err != nil || len(page.Items) != 0 || page.NextCursor != nil || page.Items == nil {
		t.Fatalf("no-match q = %+v err=%v", page, err)
	}
}

func TestPatchProject_RenameConflictArchivedAndNoOp(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.seedProject("prj_a", testOrgID, "alpha", "active", f.now)
	f.seedProject("prj_b", testOrgID, "beta", "active", f.now)
	f.seedProject("prj_arch", testOrgID, "arch", "archived", f.now)
	f.seedProject("prj_other", otherOrgID, "other", "active", f.now)
	devID := f.addMember("mem_dev", "dev-"+f.suffix+"@example.com", rbac.RoleDeveloper)

	_, err := f.svc.PatchProject(ctx, f.sess(devID), projects.PatchInput{ID: "prj_a", Name: "x"})
	wantAppErr(t, err, 403, "forbidden")

	// Rename + audit.
	f.clk.Advance(time.Minute)
	out, err := f.svc.PatchProject(ctx, f.sess(ownerUserID), projects.PatchInput{ID: "prj_a", Name: "alpha2", IP: "203.0.113.9", UserAgent: "ua"})
	if err != nil || out.Name != "alpha2" || !out.UpdatedAt.Equal(f.now.Add(time.Minute)) {
		t.Fatalf("rename = %+v %v", out, err)
	}
	ev := f.lastAudit(testOrgID, "project.renamed")
	if ev.Before["name"] != "alpha" || ev.After["name"] != "alpha2" || ev.Before["status"] != "active" || ev.After["status"] != "active" {
		t.Fatalf("audit before=%v after=%v", ev.Before, ev.After)
	}

	// No-op rename writes no audit.
	before := len(f.auditRows(testOrgID))
	if _, err := f.svc.PatchProject(ctx, f.sess(ownerUserID), projects.PatchInput{ID: "prj_a", Name: "alpha2"}); err != nil {
		t.Fatalf("no-op rename: %v", err)
	}
	if got := len(f.auditRows(testOrgID)); got != before {
		t.Fatalf("no-op rename wrote audit: %d -> %d", before, got)
	}

	// Conflict with another project's name.
	_, err = f.svc.PatchProject(ctx, f.sess(ownerUserID), projects.PatchInput{ID: "prj_a", Name: "beta"})
	wantAppErr(t, err, 409, "conflict")
	// Archived project -> 409 project_archived (T-ISO-05).
	_, err = f.svc.PatchProject(ctx, f.sess(ownerUserID), projects.PatchInput{ID: "prj_arch", Name: "new"})
	wantAppErr(t, err, 409, "project_archived")
	// Cross-org / missing -> 404.
	_, err = f.svc.PatchProject(ctx, f.sess(ownerUserID), projects.PatchInput{ID: "prj_other", Name: "hack"})
	wantAppErr(t, err, 404, "not_found")
	_, err = f.svc.PatchProject(ctx, f.sess(ownerUserID), projects.PatchInput{ID: "prj_missing", Name: "x"})
	wantAppErr(t, err, 404, "not_found")
}

// T-ISO-05 (control plane) + ADR-0003: archive/unarchive status, audit and
// gateway auth-cache invalidation for the project's keys.
func TestArchiveUnarchive_AuditStateAndCacheInvalidation(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.seedProject("prj_a", testOrgID, "alpha", "active", f.now)
	f.seedProject("prj_b", testOrgID, "beta", "active", f.now)
	h1 := f.seedKey("key_a1", "prj_a", "active")
	h2 := f.seedKey("key_a2", "prj_a", "disabled")
	otherHash := f.seedKey("key_b1", "prj_b", "active")

	arch, err := f.svc.ArchiveProject(ctx, f.sess(ownerUserID), projects.ArchiveInput{ID: "prj_a", IP: "203.0.113.9", UserAgent: "ua"})
	if err != nil {
		t.Fatalf("ArchiveProject: %v", err)
	}
	if arch.Status != "archived" || arch.ArchivedAt == nil || !arch.ArchivedAt.Equal(f.now) {
		t.Fatalf("archived = %+v", arch)
	}
	ev := f.lastAudit(testOrgID, "project.archived")
	if ev.TargetID != "prj_a" || ev.Before["status"] != "active" || ev.After["status"] != "archived" || ev.Before["name"] != "alpha" {
		t.Fatalf("audit = %+v", ev)
	}
	// All keys of the archived project are evicted from the gateway cache;
	// another project's key is untouched.
	if f.cacheExists(h1) || f.cacheExists(h2) {
		t.Error("archived project's key auth-cache entries were not invalidated")
	}
	if !f.cacheExists(otherHash) {
		t.Error("unrelated project's key cache entry was deleted")
	}
	// Archiving an already-archived project is 409 project_archived.
	_, err = f.svc.ArchiveProject(ctx, f.sess(ownerUserID), projects.ArchiveInput{ID: "prj_a"})
	wantAppErr(t, err, 409, "project_archived")
	// Cross-org archive is 404.
	_, err = f.svc.ArchiveProject(ctx, f.sess(ownerUserID), projects.ArchiveInput{ID: "prj_missing"})
	wantAppErr(t, err, 404, "not_found")

	// Unarchive restores active, clears archived_at, audits, invalidates cache.
	f.primeAuthCache(h1)
	f.clk.Advance(time.Minute)
	un, err := f.svc.UnarchiveProject(ctx, f.sess(ownerUserID), projects.ArchiveInput{ID: "prj_a"})
	if err != nil {
		t.Fatalf("UnarchiveProject: %v", err)
	}
	if un.Status != "active" || un.ArchivedAt != nil {
		t.Fatalf("unarchived = %+v", un)
	}
	ev = f.lastAudit(testOrgID, "project.unarchived")
	if ev.Before["status"] != "archived" || ev.After["status"] != "active" {
		t.Fatalf("unarchived audit = %+v", ev)
	}
	if f.cacheExists(h1) {
		t.Error("unarchived project's key cache entry was not invalidated")
	}
	// Unarchiving an active project is a no-op without audit.
	before := len(f.auditRows(testOrgID))
	if out, err := f.svc.UnarchiveProject(ctx, f.sess(ownerUserID), projects.ArchiveInput{ID: "prj_a"}); err != nil || out.Status != "active" {
		t.Fatalf("no-op unarchive = %+v %v", out, err)
	}
	if got := len(f.auditRows(testOrgID)); got != before {
		t.Fatalf("no-op unarchive wrote audit: %d -> %d", before, got)
	}
}

// Delete requires the caller's current password, soft-deletes the project and
// revokes+soft-deletes its keys (immediately invalidating their auth cache).
func TestDeleteProject_RequiresPasswordRevokesKeysAndInvalidatesCache(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.seedProject("prj_a", testOrgID, "alpha", "active", f.now)
	hActive := f.seedKey("key_a1", "prj_a", "active")
	hRevoked := f.seedKey("key_a2", "prj_a", "revoked")
	f.seedProject("prj_other", otherOrgID, "other", "active", f.now)
	devID := f.addMember("mem_dev", "dev-"+f.suffix+"@example.com", rbac.RoleDeveloper)

	// Missing password -> 400 validation_failed param password.
	err := f.svc.DeleteProject(ctx, f.sess(ownerUserID), projects.DeleteInput{ID: "prj_a"})
	if e := wantAppErr(t, err, 400, "validation_failed"); e.Param == nil || *e.Param != "password" {
		t.Fatalf("missing password param = %v", e.Param)
	}
	// Wrong password -> 401 invalid_credentials.
	err = f.svc.DeleteProject(ctx, f.sess(ownerUserID), projects.DeleteInput{ID: "prj_a", Password: "wrong-password-123"})
	wantAppErr(t, err, 401, "invalid_credentials")
	// Cross-org id -> 404 not_found even with a valid password (never leak).
	err = f.svc.DeleteProject(ctx, f.sess(ownerUserID), projects.DeleteInput{ID: "prj_other", Password: testPW})
	wantAppErr(t, err, 404, "not_found")
	// Developer lacks ProjectManage.
	err = f.svc.DeleteProject(ctx, f.sess(devID), projects.DeleteInput{ID: "prj_a", Password: testPW})
	wantAppErr(t, err, 403, "forbidden")

	// Project must still exist after the rejected attempts.
	var status string
	if err := f.db.QueryRow(`SELECT status FROM projects WHERE id = 'prj_a'`).Scan(&status); err != nil || status != "active" {
		t.Fatalf("project status = %q err=%v after rejected deletes", status, err)
	}

	if err := f.svc.DeleteProject(ctx, f.sess(ownerUserID), projects.DeleteInput{ID: "prj_a", Password: testPW, IP: "203.0.113.9", UserAgent: "ua-del"}); err != nil {
		t.Fatalf("DeleteProject: %v", err)
	}
	var deletedStatus string
	var deletedAt, archivedAt sql.NullTime
	if err := f.db.QueryRow(`SELECT status, deleted_at, archived_at FROM projects WHERE id = 'prj_a'`).Scan(&deletedStatus, &deletedAt, &archivedAt); err != nil {
		t.Fatal(err)
	}
	if deletedStatus != "deleted" || !deletedAt.Valid || !deletedAt.Time.Equal(f.now) {
		t.Fatalf("project after delete: status=%q deleted_at=%v", deletedStatus, deletedAt)
	}
	// Keys: active -> revoked + deleted; already-revoked -> deleted only.
	var k1Status, k2Status string
	var k1Deleted, k1Revoked, k2Deleted sql.NullTime
	if err := f.db.QueryRow(`SELECT status, deleted_at, revoked_at FROM api_keys WHERE key_id = 'key_a1'`).Scan(&k1Status, &k1Deleted, &k1Revoked); err != nil {
		t.Fatal(err)
	}
	if err := f.db.QueryRow(`SELECT status, deleted_at FROM api_keys WHERE key_id = 'key_a2'`).Scan(&k2Status, &k2Deleted); err != nil {
		t.Fatal(err)
	}
	if k1Status != "revoked" || !k1Deleted.Valid || !k1Revoked.Valid || !k1Revoked.Time.Equal(f.now) {
		t.Fatalf("key_a1 after delete: status=%q deleted=%v revoked=%v", k1Status, k1Deleted, k1Revoked)
	}
	if k2Status != "revoked" || !k2Deleted.Valid {
		t.Fatalf("key_a2 after delete: status=%q deleted=%v", k2Status, k2Deleted)
	}
	// Auth cache entries invalidated for all keys of the project.
	if f.cacheExists(hActive) || f.cacheExists(hRevoked) {
		t.Error("deleted project's key auth-cache entries were not invalidated")
	}
	// Audit: project.deleted + api_key.revoked for the newly revoked key only.
	ev := f.lastAudit(testOrgID, "project.deleted")
	if ev.TargetID != "prj_a" || ev.Before["name"] != "alpha" || ev.Before["status"] != "active" || ev.After["status"] != "deleted" || ev.IP != "203.0.113.9" {
		t.Fatalf("project.deleted audit = %+v", ev)
	}
	rows := f.auditRows(testOrgID)
	revokedCount := 0
	for _, r := range rows {
		if r.Action == "api_key.revoked" {
			revokedCount++
			if r.TargetID != "key_a1" || r.After["status"] != "revoked" || r.Before["status"] != "active" {
				t.Errorf("api_key.revoked audit = %+v", r)
			}
			if _, hasPlain := r.After["secret"]; hasPlain {
				t.Error("key audit contains plaintext")
			}
		}
	}
	if revokedCount != 1 {
		t.Errorf("api_key.revoked audit count = %d, want 1 (only the active key transitions)", revokedCount)
	}
	// The project is now invisible and its name is reusable.
	_, err = f.svc.GetProject(ctx, f.sess(ownerUserID), "prj_a")
	wantAppErr(t, err, 404, "not_found")
	if _, err := f.svc.CreateProject(ctx, f.sess(ownerUserID), projects.CreateInput{Name: "alpha"}); err != nil {
		t.Fatalf("re-create deleted name: %v", err)
	}
	// An archived project is read-only: deleting it is 409 project_archived
	// until it is restored (docs/api/console-api.md §7).
	f.seedProject("prj_arch", testOrgID, "arch", "archived", f.now)
	err = f.svc.DeleteProject(ctx, f.sess(ownerUserID), projects.DeleteInput{ID: "prj_arch", Password: testPW})
	wantAppErr(t, err, 409, "project_archived")
}

// Edge cases: nil clock/redis defaults, unauthenticated calls, name validation
// on patch, expiry metadata on delete, and deleting a project with no keys.
func TestProjects_EdgeCasesAndNilDependencies(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()

	// A service constructed with nil clock and nil redis still works (defaults).
	bare := projects.NewService(f.db, nil, nil)
	out, err := bare.CreateProject(ctx, f.sess(ownerUserID), projects.CreateInput{Name: "bare"})
	if err != nil || out.Name != "bare" || out.Status != "active" {
		t.Fatalf("bare create = %+v %v", out, err)
	}
	// Archive/unarchive/delete with nil redis: cache invalidation is a no-op.
	if _, err := bare.ArchiveProject(ctx, f.sess(ownerUserID), projects.ArchiveInput{ID: out.ID}); err != nil {
		t.Fatalf("bare archive: %v", err)
	}
	if _, err := bare.UnarchiveProject(ctx, f.sess(ownerUserID), projects.ArchiveInput{ID: out.ID}); err != nil {
		t.Fatalf("bare unarchive: %v", err)
	}
	if err := bare.DeleteProject(ctx, f.sess(ownerUserID), projects.DeleteInput{ID: out.ID, Password: testPW}); err != nil {
		t.Fatalf("bare delete (no keys): %v", err)
	}

	// No session -> 401 unauthenticated on every operation.
	_, err = f.svc.CreateProject(ctx, nil, projects.CreateInput{Name: "x"})
	wantAppErr(t, err, 401, "unauthenticated")
	_, err = f.svc.ListProjects(ctx, nil, projects.ListInput{})
	wantAppErr(t, err, 401, "unauthenticated")
	_, err = f.svc.GetProject(ctx, nil, "prj_x")
	wantAppErr(t, err, 401, "unauthenticated")
	_, err = f.svc.PatchProject(ctx, nil, projects.PatchInput{ID: "prj_x", Name: "y"})
	wantAppErr(t, err, 401, "unauthenticated")
	_, err = f.svc.ArchiveProject(ctx, nil, projects.ArchiveInput{ID: "prj_x"})
	wantAppErr(t, err, 401, "unauthenticated")
	_, err = f.svc.UnarchiveProject(ctx, nil, projects.ArchiveInput{ID: "prj_x"})
	wantAppErr(t, err, 401, "unauthenticated")
	err = f.svc.DeleteProject(ctx, nil, projects.DeleteInput{ID: "prj_x", Password: testPW})
	wantAppErr(t, err, 401, "unauthenticated")

	// Empty patch name -> 400 validation_failed param name.
	f.seedProject("prj_edge", testOrgID, "edge", "active", f.now)
	_, err = f.svc.PatchProject(ctx, f.sess(ownerUserID), projects.PatchInput{ID: "prj_edge", Name: "  "})
	if e := wantAppErr(t, err, 400, "validation_failed"); e.Param == nil || *e.Param != "name" {
		t.Fatalf("patch empty name param = %v", e.Param)
	}
	// Empty create name.
	_, err = f.svc.CreateProject(ctx, f.sess(ownerUserID), projects.CreateInput{Name: ""})
	if e := wantAppErr(t, err, 400, "validation_failed"); e.Param == nil || *e.Param != "name" {
		t.Fatalf("create empty name param = %v", e.Param)
	}
	// Invalid limit on list.
	_, err = f.svc.ListProjects(ctx, f.sess(ownerUserID), projects.ListInput{Limit: -5})
	if e := wantAppErr(t, err, 400, "validation_failed"); e.Param == nil || *e.Param != "limit" {
		t.Fatalf("list negative limit param = %v", e.Param)
	}
	// Archived project is still readable via GetProject.
	if _, err := f.svc.ArchiveProject(ctx, f.sess(ownerUserID), projects.ArchiveInput{ID: "prj_edge"}); err != nil {
		t.Fatal(err)
	}
	got, err := f.svc.GetProject(ctx, f.sess(ownerUserID), "prj_edge")
	if err != nil || got.Status != "archived" || got.ArchivedAt == nil {
		t.Fatalf("get archived = %+v %v", got, err)
	}

	// Deleting a project whose key has expires_at records expires_at in the
	// api_key.revoked audit before/after and soft-deletes the key.
	exp := f.now.Add(24 * time.Hour).UTC().Format(time.RFC3339)
	keyOut, err := keysServiceCreate(t, f, "prj_edge", "expiring", exp)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.UnarchiveProject(ctx, f.sess(ownerUserID), projects.ArchiveInput{ID: "prj_edge"}); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.DeleteProject(ctx, f.sess(ownerUserID), projects.DeleteInput{ID: "prj_edge", Password: testPW}); err != nil {
		t.Fatalf("delete project with expiring key: %v", err)
	}
	ev := f.lastAudit(testOrgID, "api_key.revoked")
	if ev.TargetID != keyOut || ev.Before["expires_at"] != exp || ev.After["expires_at"] != exp {
		t.Fatalf("delete-revoked key audit = %+v", ev)
	}
	// The soft-deleted key's auth cache is invalidated too.
	var hash string
	if err := f.db.QueryRow(`SELECT key_hash FROM api_keys WHERE key_id = $1`, keyOut).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	if f.cacheExists(hash) {
		t.Error("auth cache not invalidated for deleted project key with expiry")
	}
}

// keysServiceCreate inserts a key through the keys service so the delete path
// exercises the real apikey/auth-cache wiring.
func keysServiceCreate(t *testing.T, f *fixture, projectID, name, expiresAt string) (string, error) {
	t.Helper()
	f.mustExec(`INSERT INTO api_keys (org_id, key_id, project_id, name, key_hash, last4, status, expires_at, created_by, created_at, updated_at)
		VALUES ($1, 'key_01PROJECTTESTEXPIRY00000001', $2, $3, $4, 'abcd', 'active', $5, $6, $7, $7)`,
		testOrgID, projectID, name, apikey.Hash("sk-"+strings.Repeat("E", 43)), expiresAt, ownerUserID, f.now)
	f.primeAuthCache(apikey.Hash("sk-" + strings.Repeat("E", 43)))
	return "key_01PROJECTTESTEXPIRY00000001", nil
}

// seedAuditPartitions provisions the audit monthly partitions for the fake
// clock month used by the fixtures: with the audit writer now following the
// injected clock (review A19), rows land in the fixed fake-clock month and
// must have a partition (the real current month's partitions are created by
// the migrations for every brand-new TempDB, but the fixtures pin 2026-06-01).
func seedAuditPartitions(t *testing.T, db *sql.DB, now time.Time) {
	t.Helper()
	for i := 0; i < 4; i++ {
		for _, table := range []string{"audit_events", "ops_audit_events"} {
			if _, err := partition.EnsureMonth(context.Background(), db, table, now.AddDate(0, i, 0)); err != nil {
				t.Fatalf("ensure %s partition: %v", table, err)
			}
		}
	}
}
