package middleware_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/poorCode/sass-platform/backend/console-api/internal/access"
	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/middleware"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
)

const testOrg = "org_01RBACTESTORG000000000001"

func seedRBAC(t *testing.T) *sql.DB {
	t.Helper()
	db, _ := dbtest.TempDB(t)
	if _, err := db.Exec(`INSERT INTO organizations (id, name, status) VALUES ($1, 'Acme', 'active')`, testOrg); err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"usr_owner", "usr_admin", "usr_dev", "usr_viewer", "usr_removed", "usr_none"} {
		if _, err := db.Exec(`INSERT INTO users (user_id, email, password_hash, status) VALUES ($1, $2, 'x', 'active')`, u, u+"@example.com"); err != nil {
			t.Fatal(err)
		}
	}
	roles := map[string]string{
		"usr_owner": "owner", "usr_admin": "admin", "usr_dev": "developer", "usr_viewer": "viewer",
	}
	for user, role := range roles {
		if _, err := db.Exec(`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ($1, $2, $3, $4, 'active')`,
			"mem_"+user, user, testOrg, role); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ('mem_usr_removed', 'usr_removed', $1, 'admin', 'removed')`, testOrg); err != nil {
		t.Fatal(err)
	}
	return db
}

func rbacRequest(userID, method, path string) *http.Request {
	req := httptest.NewRequest(method, path, nil)
	ctx := auth.WithSession(req.Context(), &auth.Session{UserID: userID, CurrentOrgID: testOrg, Role: "viewer"}) // deliberately stale snapshot role
	return req.WithContext(ctx)
}

func errorEnvelopeCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var env struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode error envelope %q: %v", rec.Body.String(), err)
	}
	return env.Error.Code
}

// T-ISO-04: the RBAC matrix (docs/api/console-api.md §3) is enforced by the
// middleware for every role; unauthorized roles get 403 forbidden.
func TestRBACMiddleware_MatrixPerRole(t *testing.T) {
	t.Parallel()
	db := seedRBAC(t)
	mw := middleware.NewRBACMiddleware(db)

	cases := []struct {
		method, path string
		perm         rbac.Permission
	}{
		{http.MethodGet, "/console/api/org", rbac.Read},
		{http.MethodGet, "/console/api/members", rbac.Read},
		{http.MethodGet, "/console/api/invitations", rbac.Read},
		{http.MethodGet, "/console/api/projects", rbac.Read},
		{http.MethodGet, "/console/api/projects/prj_1", rbac.Read},
		{http.MethodGet, "/console/api/projects/prj_1/keys", rbac.Read},
		{http.MethodGet, "/console/api/projects/prj_1/quota", rbac.Read},
		{http.MethodGet, "/console/api/usage", rbac.Read},
		{http.MethodGet, "/console/api/call-records", rbac.Read},
		{http.MethodGet, "/console/api/call-records/req_1", rbac.Read},
		{http.MethodGet, "/console/api/models", rbac.Read},
		{http.MethodPatch, "/console/api/org", rbac.OrgManage},
		{http.MethodPost, "/console/api/members/leave", rbac.SelfManage},
		{http.MethodPost, "/console/api/session/org", rbac.SelfManage},
		{http.MethodPatch, "/console/api/members/mem_1", rbac.MemberManage},
		{http.MethodDelete, "/console/api/members/mem_1", rbac.MemberManage},
		{http.MethodPost, "/console/api/invitations", rbac.MemberManage},
		{http.MethodPost, "/console/api/invitations/inv_1/resend", rbac.MemberManage},
		{http.MethodDelete, "/console/api/invitations/inv_1", rbac.MemberManage},
		{http.MethodPost, "/console/api/projects", rbac.ProjectManage},
		{http.MethodPatch, "/console/api/projects/prj_1", rbac.ProjectManage},
		{http.MethodPost, "/console/api/projects/prj_1/archive", rbac.ProjectManage},
		{http.MethodPost, "/console/api/projects/prj_1/unarchive", rbac.ProjectManage},
		{http.MethodDelete, "/console/api/projects/prj_1", rbac.ProjectManage},
		{http.MethodPost, "/console/api/projects/prj_1/keys", rbac.APIKeyWrite},
		{http.MethodPatch, "/console/api/keys/key_1", rbac.APIKeyWrite},
		{http.MethodPost, "/console/api/keys/key_1/disable", rbac.APIKeyWrite},
		{http.MethodPost, "/console/api/keys/key_1/enable", rbac.APIKeyWrite},
		{http.MethodPost, "/console/api/keys/key_1/rotate", rbac.APIKeyWrite},
		{http.MethodDelete, "/console/api/keys/key_1", rbac.APIKeyWrite},
		{http.MethodGet, "/console/api/keys/key_1/events", rbac.AuditRead},
		{http.MethodGet, "/console/api/audit-events", rbac.AuditRead},
		{http.MethodGet, "/console/api/personal/api-key", rbac.Read},
		{http.MethodPost, "/console/api/personal/api-key", rbac.SelfManage},
		{http.MethodPost, "/console/api/personal/api-key/rotate", rbac.SelfManage},
		{http.MethodGet, "/console/api/personal/quota", rbac.Read},
		{http.MethodGet, "/console/api/personal/usage", rbac.Read},
		{http.MethodPatch, "/console/api/members/mem_1/personal-quota", rbac.MemberManage},
		{http.MethodPost, "/console/api/personal/quota-requests", rbac.SelfManage},
		{http.MethodGet, "/console/api/personal/quota-requests", rbac.Read},
		{http.MethodPost, "/console/api/personal/quota-requests/qtr_1/cancel", rbac.SelfManage},
		{http.MethodGet, "/console/api/quota-requests", rbac.MemberManage},
		{http.MethodPost, "/console/api/quota-requests/qtr_1/approve", rbac.MemberManage},
		{http.MethodPost, "/console/api/quota-requests/qtr_1/reject", rbac.MemberManage},
	}
	users := map[string]string{
		"owner": "usr_owner", "admin": "usr_admin", "developer": "usr_dev", "viewer": "usr_viewer",
	}
	for _, tc := range cases {
		for _, role := range rbac.Roles() {
			user := users[role]
			nextCalled := false
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				nextCalled = true
				if got := access.ActorFromContext(r.Context()); got == nil || got.Role != role {
					t.Errorf("ctx actor = %+v, want role %q", got, role)
				}
				if sess := auth.SessionFromContext(r.Context()); sess == nil || sess.Role != role {
					t.Errorf("ctx session role = %v, want %q", sess, role)
				}
				w.WriteHeader(http.StatusOK)
			})
			rec := httptest.NewRecorder()
			mw.Handle(next).ServeHTTP(rec, rbacRequest(user, tc.method, tc.path))
			wantAllowed := rbac.Can(role, tc.perm)
			if wantAllowed {
				if rec.Code != http.StatusOK || !nextCalled {
					t.Errorf("%s %s as %s: status=%d called=%v, want 200", tc.method, tc.path, role, rec.Code, nextCalled)
				}
				continue
			}
			if rec.Code != http.StatusForbidden || nextCalled {
				t.Errorf("%s %s as %s: status=%d called=%v, want 403 forbidden", tc.method, tc.path, role, rec.Code, nextCalled)
			}
			if code := errorEnvelopeCode(t, rec); code != "forbidden" {
				t.Errorf("%s %s as %s: code=%q, want forbidden", tc.method, tc.path, role, code)
			}
		}
	}
}

// T-ISO-04: role changes are evaluated live from the memberships table, not
// from the session snapshot; a session snapshot role is never trusted.
func TestRBACMiddleware_RoleChangeTakesEffectImmediately(t *testing.T) {
	t.Parallel()
	db := seedRBAC(t)
	mw := middleware.NewRBACMiddleware(db)
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })

	// usr_dev starts as developer: PATCH /org is forbidden.
	rec := httptest.NewRecorder()
	mw.Handle(ok).ServeHTTP(rec, rbacRequest("usr_dev", http.MethodPatch, "/console/api/org"))
	if rec.Code != http.StatusForbidden || errorEnvelopeCode(t, rec) != "forbidden" {
		t.Fatalf("developer PATCH /org status = %d body=%s, want 403 forbidden", rec.Code, rec.Body.String())
	}

	// Promote in the DB; the very next request succeeds even though the
	// session snapshot role in context is stale ("viewer").
	if _, err := db.Exec(`UPDATE memberships SET role = 'admin' WHERE user_id = 'usr_dev' AND org_id = $1`, testOrg); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	mw.Handle(ok).ServeHTTP(rec, rbacRequest("usr_dev", http.MethodPatch, "/console/api/org"))
	if rec.Code != http.StatusOK {
		t.Fatalf("promoted developer PATCH /org status = %d, want 200", rec.Code)
	}

	// Demote; next request is forbidden again.
	if _, err := db.Exec(`UPDATE memberships SET role = 'viewer' WHERE user_id = 'usr_dev' AND org_id = $1`, testOrg); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	mw.Handle(ok).ServeHTTP(rec, rbacRequest("usr_dev", http.MethodPatch, "/console/api/org"))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("demoted member PATCH /org status = %d, want 403", rec.Code)
	}
}

// T-ISO-04: a removed membership (or a missing one) is forbidden.
func TestRBACMiddleware_RemovedOrMissingMembershipIsForbidden(t *testing.T) {
	t.Parallel()
	db := seedRBAC(t)
	mw := middleware.NewRBACMiddleware(db)
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })

	for _, user := range []string{"usr_removed", "usr_none"} {
		rec := httptest.NewRecorder()
		mw.Handle(ok).ServeHTTP(rec, rbacRequest(user, http.MethodGet, "/console/api/org"))
		if rec.Code != http.StatusForbidden || errorEnvelopeCode(t, rec) != "forbidden" {
			t.Errorf("user %s status = %d body=%s, want 403 forbidden", user, rec.Code, rec.Body.String())
		}
	}
}

func TestRBACMiddleware_MissingSessionIsUnauthenticated(t *testing.T) {
	t.Parallel()
	db := seedRBAC(t)
	mw := middleware.NewRBACMiddleware(db)
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })

	rec := httptest.NewRecorder()
	mw.Handle(ok).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/console/api/org", nil))
	if rec.Code != http.StatusUnauthorized || errorEnvelopeCode(t, rec) != "unauthenticated" {
		t.Fatalf("no session status = %d body=%s, want 401 unauthenticated", rec.Code, rec.Body.String())
	}
}

// An unmapped route on a route group that mounts RBACMiddleware fails closed.
func TestRBACMiddleware_UnmappedRouteFailsClosed(t *testing.T) {
	t.Parallel()
	db := seedRBAC(t)
	mw := middleware.NewRBACMiddleware(db)
	called := false
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true; w.WriteHeader(http.StatusOK) })

	rec := httptest.NewRecorder()
	mw.Handle(ok).ServeHTTP(rec, rbacRequest("usr_owner", http.MethodDelete, "/console/api/not-a-route"))
	if rec.Code != http.StatusInternalServerError || called {
		t.Fatalf("unmapped route status = %d called=%v, want 500 internal_error", rec.Code, called)
	}
	if code := errorEnvelopeCode(t, rec); code != "internal_error" {
		t.Fatalf("unmapped route code = %q, want internal_error", code)
	}
}

// The middleware must not confuse /members/leave (literal) with
// /members/:id, regardless of method.
func TestRBACMiddleware_LiteralSegmentWinsOverParam(t *testing.T) {
	t.Parallel()
	db := seedRBAC(t)
	mw := middleware.NewRBACMiddleware(db)
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })

	// Viewer may leave (SelfManage).
	rec := httptest.NewRecorder()
	mw.Handle(ok).ServeHTTP(rec, rbacRequest("usr_viewer", http.MethodPost, "/console/api/members/leave"))
	if rec.Code != http.StatusOK {
		t.Fatalf("viewer POST /members/leave status = %d, want 200", rec.Code)
	}
	// Viewer may not delete a member (MemberManage).
	rec = httptest.NewRecorder()
	mw.Handle(ok).ServeHTTP(rec, rbacRequest("usr_viewer", http.MethodDelete, "/console/api/members/mem_1"))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("viewer DELETE /members/mem_1 status = %d, want 403", rec.Code)
	}
}

// A database failure during role evaluation is an internal error, never a
// silent allow.
func TestRBACMiddleware_DBErrorIsInternalError(t *testing.T) {
	t.Parallel()
	db := seedRBAC(t)
	mw := middleware.NewRBACMiddleware(db)
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	// CASCADE drops the personal_api_keys FK that references memberships.
	if _, err := db.Exec(`DROP TABLE memberships CASCADE`); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	req := rbacRequest("usr_owner", http.MethodGet, "/console/api/org")
	req = req.WithContext(context.Background())
	req = req.WithContext(auth.WithSession(req.Context(), &auth.Session{UserID: "usr_owner", CurrentOrgID: testOrg}))
	mw.Handle(ok).ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError || errorEnvelopeCode(t, rec) != "internal_error" {
		t.Fatalf("db error status = %d body=%s, want 500 internal_error", rec.Code, rec.Body.String())
	}
}

// Every protected route declared in the goctl contract must have an RBAC
// permission mapping; a newly added endpoint cannot ship without one
// (PermissionFor fails closed at runtime).
func TestRBACMiddleware_EveryProtectedContractRouteIsMapped(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Join("..", "..", "console-api.api"))
	if err != nil {
		t.Fatalf("read contract: %v", err)
	}
	groupRe := regexp.MustCompile(`@server\s*\(([^)]*)\)`)
	routeRe := regexp.MustCompile(`(?m)^\s*(get|post|patch|put|delete)\s+(/\S+)`)
	prefixRe := regexp.MustCompile(`prefix:\s*(\S+)`)

	text := string(raw)
	groups := groupRe.FindAllStringSubmatchIndex(text, -1)
	if len(groups) == 0 {
		t.Fatal("no @server groups in contract")
	}
	checked := 0
	for gi, g := range groups {
		block := text[g[0]:g[1]]
		end := len(text)
		if gi+1 < len(groups) {
			end = groups[gi+1][0]
		}
		body := text[g[1]:end]
		if !strings.Contains(block, "RBACMiddleware") {
			continue // public / health group: no RBAC
		}
		prefix := ""
		if m := prefixRe.FindStringSubmatch(block); m != nil {
			prefix = strings.TrimRight(m[1], "/")
		}
		for _, m := range routeRe.FindAllStringSubmatch(body, -1) {
			method := strings.ToUpper(m[1])
			fullPath := prefix + m[2]
			checked++
			if _, ok := middleware.PermissionFor(method, fullPath); !ok {
				t.Errorf("protected route %s %s has no RBAC permission mapping", method, fullPath)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no protected routes found in contract")
	}
	// 59 contract endpoints - 7 public auth endpoints = 52 protected routes.
	if checked != 52 {
		t.Fatalf("checked %d protected routes, want 52", checked)
	}
}
