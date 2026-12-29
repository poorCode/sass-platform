package access_test

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/poorCode/sass-platform/backend/console-api/internal/access"
	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/password"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
)

const (
	testOrg = "org_01ACCESSTEST0000000000001"
	testPW  = "correct-horse-battery"
)

func seed(t *testing.T) *sql.DB {
	t.Helper()
	db, _ := dbtest.TempDB(t)
	hash, err := password.Hash(testPW)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO organizations (id, name, status) VALUES ($1, 'Acme', 'active')`, []any{testOrg}},
		{`INSERT INTO users (user_id, email, password_hash, status) VALUES ('usr_owner', 'owner@example.com', $1, 'active')`, []any{hash}},
		{`INSERT INTO users (user_id, email, password_hash, status) VALUES ('usr_dev', 'dev@example.com', $1, 'active')`, []any{hash}},
		{`INSERT INTO users (user_id, email, password_hash, status) VALUES ('usr_outsider', 'out@example.com', $1, 'active')`, []any{hash}},
		{`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ('mem_owner', 'usr_owner', $1, 'owner', 'active')`, []any{testOrg}},
		{`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ('mem_dev', 'usr_dev', $1, 'developer', 'active')`, []any{testOrg}},
	} {
		if _, err := db.Exec(q.sql, q.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	return db
}

func sess(userID string) *auth.Session {
	return &auth.Session{UserID: userID, CurrentOrgID: testOrg, Role: "stale-snapshot-role"}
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
		t.Fatalf("err = %d %q, want %d %q", appErr.Status, appErr.Code, status, code)
	}
	return appErr
}

func TestRequirePermission_UsesLiveMembershipRole(t *testing.T) {
	t.Parallel()
	db := seed(t)
	ctx := context.Background()

	memID, role, err := access.RequirePermission(ctx, db, sess("usr_owner"), rbac.ProjectManage)
	if err != nil || memID != "mem_owner" || role != rbac.RoleOwner {
		t.Fatalf("owner = %q %q %v", memID, role, err)
	}
	// Developer snapshot claims nothing; the live role is developer.
	_, role, err = access.RequirePermission(ctx, db, sess("usr_dev"), rbac.Read)
	if err != nil || role != rbac.RoleDeveloper {
		t.Fatalf("dev read = %q %v", role, err)
	}
	_, _, err = access.RequirePermission(ctx, db, sess("usr_dev"), rbac.ProjectManage)
	wantAppErr(t, err, 403, "forbidden")
	// No membership in the org -> 403 forbidden.
	_, _, err = access.RequirePermission(ctx, db, sess("usr_outsider"), rbac.Read)
	wantAppErr(t, err, 403, "forbidden")
	// No session -> 401 unauthenticated.
	_, _, err = access.RequirePermission(ctx, db, nil, rbac.Read)
	wantAppErr(t, err, 401, "unauthenticated")
	_, _, err = access.RequirePermission(ctx, db, &auth.Session{UserID: "", CurrentOrgID: testOrg}, rbac.Read)
	wantAppErr(t, err, 401, "unauthenticated")
}

func TestScopeFor(t *testing.T) {
	t.Parallel()
	scope, err := access.ScopeFor(sess("usr_owner"))
	if err != nil || scope.OrgID() != testOrg {
		t.Fatalf("ScopeFor = %q %v", scope.OrgID(), err)
	}
	_, err = access.ScopeFor(nil)
	wantAppErr(t, err, 401, "unauthenticated")
}

func TestVerifyPassword(t *testing.T) {
	t.Parallel()
	db := seed(t)
	ctx := context.Background()
	if err := access.VerifyPassword(ctx, db, "usr_owner", testPW); err != nil {
		t.Fatalf("VerifyPassword(correct) = %v", err)
	}
	err := access.VerifyPassword(ctx, db, "usr_owner", "wrong-password-123")
	wantAppErr(t, err, 401, "invalid_credentials")
	err = access.VerifyPassword(ctx, db, "usr_owner", "")
	if e := wantAppErr(t, err, 400, "validation_failed"); e.Param == nil || *e.Param != "password" {
		t.Fatalf("missing password param = %v", e.Param)
	}
	err = access.VerifyPassword(ctx, db, "usr_missing", testPW)
	wantAppErr(t, err, 401, "unauthenticated")
}

func TestCleanName(t *testing.T) {
	t.Parallel()
	got, err := access.CleanName("  default project  ")
	if err != nil || got != "default project" {
		t.Fatalf("CleanName = %q %v", got, err)
	}
	_, err = access.CleanName("   ")
	if e := wantAppErr(t, err, 400, "validation_failed"); e.Param == nil || *e.Param != "name" {
		t.Fatalf("empty name err = %v", err)
	}
	if _, err := access.CleanName(strings.Repeat("a", 100)); err != nil {
		t.Fatalf("100-char name rejected: %v", err)
	}
	_, err = access.CleanName(strings.Repeat("a", 101))
	if e := wantAppErr(t, err, 400, "validation_failed"); e.Param == nil || *e.Param != "name" {
		t.Fatalf("long name err = %v", err)
	}
}

func TestSessionScopeID(t *testing.T) {
	t.Parallel()
	ctx := auth.WithSession(context.Background(), &auth.Session{CurrentOrgID: testOrg, UserID: "usr_dev"})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "/", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := access.SessionScopeID(req); got != testOrg+":usr_dev" {
		t.Fatalf("SessionScopeID(with session) = %q, want %q", got, testOrg+":usr_dev")
	}
	// No session, or a partial session, yields "" so idempotency.Wrap disables
	// dedupe instead of sharing a scope across members.
	noSess, _ := http.NewRequest(http.MethodPost, "/", nil)
	if got := access.SessionScopeID(noSess); got != "" {
		t.Fatalf("SessionScopeID(no session) = %q, want empty", got)
	}
	partial, _ := http.NewRequestWithContext(auth.WithSession(context.Background(), &auth.Session{CurrentOrgID: testOrg}), http.MethodPost, "/", nil)
	if got := access.SessionScopeID(partial); got != "" {
		t.Fatalf("SessionScopeID(no user) = %q, want empty", got)
	}
	partial, _ = http.NewRequestWithContext(auth.WithSession(context.Background(), &auth.Session{UserID: "usr_dev"}), http.MethodPost, "/", nil)
	if got := access.SessionScopeID(partial); got != "" {
		t.Fatalf("SessionScopeID(no org) = %q, want empty", got)
	}
}

// The RBAC middleware resolves the live Actor once and stores it in the
// request context; RequirePermission consults that Actor instead of querying
// memberships again. A context Actor that belongs to a different (user, org)
// is ignored and the live membership is read instead.
func TestRequirePermission_UsesResolvedActorFromContext(t *testing.T) {
	t.Parallel()
	db := seed(t)
	ctx := auth.WithSession(context.Background(), sess("usr_dev"))

	// The DB says usr_dev is a developer: ProjectManage is forbidden...
	_, _, err := access.RequirePermission(ctx, db, sess("usr_dev"), rbac.ProjectManage)
	wantAppErr(t, err, 403, "forbidden")

	// ...but a live Actor resolved by the middleware with the admin role in
	// the same org lets the check pass without re-reading the row.
	actor := &access.Actor{MemberID: "mem_dev", UserID: "usr_dev", OrgID: testOrg, Role: rbac.RoleAdmin}
	withActor := access.WithActor(ctx, actor)
	if got := access.ActorFromContext(withActor); got == nil || got.Role != rbac.RoleAdmin {
		t.Fatalf("ActorFromContext = %+v", got)
	}
	memID, role, err := access.RequirePermission(withActor, db, sess("usr_dev"), rbac.ProjectManage)
	if err != nil || memID != "mem_dev" || role != rbac.RoleAdmin {
		t.Fatalf("with actor = %q %q %v", memID, role, err)
	}

	// An Actor for another user/org is not trusted: the live row wins.
	staleOwner := &access.Actor{MemberID: "mem_owner", UserID: "usr_owner", OrgID: testOrg, Role: rbac.RoleOwner}
	_, _, err = access.RequirePermission(access.WithActor(ctx, staleOwner), db, sess("usr_dev"), rbac.ProjectManage)
	wantAppErr(t, err, 403, "forbidden")
	// No actor, nil ctx: ActorFromContext is nil.
	if access.ActorFromContext(context.Background()) != nil || access.ActorFromContext(nil) != nil {
		t.Fatal("ActorFromContext(background) != nil")
	}
}

func TestResolve_LiveActor(t *testing.T) {
	t.Parallel()
	db := seed(t)
	ctx := context.Background()

	actor, err := access.Resolve(ctx, db, sess("usr_owner"))
	if err != nil || actor.MemberID != "mem_owner" || actor.Role != rbac.RoleOwner || actor.OrgID != testOrg || actor.UserID != "usr_owner" {
		t.Fatalf("Resolve(owner) = %+v %v", actor, err)
	}
	// Outsider: no active membership -> 403 forbidden.
	_, err = access.Resolve(ctx, db, sess("usr_outsider"))
	wantAppErr(t, err, 403, "forbidden")
	// No session -> 401 unauthenticated.
	_, err = access.Resolve(ctx, db, nil)
	wantAppErr(t, err, 401, "unauthenticated")
}
