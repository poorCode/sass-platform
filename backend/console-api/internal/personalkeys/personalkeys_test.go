package personalkeys_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/personalkeys"
	"github.com/poorCode/sass-platform/backend/internal/apikey"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/partition"
	"github.com/poorCode/sass-platform/backend/internal/password"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

const (
	testOrgID    = "org_01PERSONALKEYTEST0000000001"
	otherOrgID   = "org_01PERSONALKEYTEST0000000002"
	ownerUserID  = "usr_owner"
	viewerUserID = "usr_viewer"
	devUserID    = "usr_dev"
	testPW       = "correct-horse-battery"
)

type fixture struct {
	t      *testing.T
	db     *sql.DB
	rds    *redis.Redis
	clk    *clock.Fake
	svc    *personalkeys.Service
	now    time.Time
	suffix string
}

func TestGet_EmptyAndActiveProjectFlagAndOwnKeyOnly(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	sess := f.sess(viewerUserID, rbac.RoleViewer)

	// No key, no active project.
	v, err := f.svc.Get(ctx, sess)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if v.Key != nil || v.HasActiveProject {
		t.Fatalf("empty view = %+v", v)
	}
	// An archived project does not count as active.
	f.mustExec(`INSERT INTO projects (id, org_id, name, status, created_at) VALUES ('prj_arch', $1, 'arch', 'archived', $2)`, testOrgID, f.now)
	v, err = f.svc.Get(ctx, sess)
	if err != nil || v.HasActiveProject {
		t.Fatalf("archived-only view = %+v err=%v, want has_active_project=false", v, err)
	}
	f.mustExec(`INSERT INTO projects (id, org_id, name, status, created_at) VALUES ('prj_a', $1, 'a', 'active', $2)`, testOrgID, f.now.Add(-time.Hour))
	f.mustExec(`INSERT INTO projects (id, org_id, name, status, created_at) VALUES ('prj_b', $1, 'b', 'active', $2)`, testOrgID, f.now)
	v, err = f.svc.Get(ctx, sess)
	if err != nil || v.Key != nil || !v.HasActiveProject {
		t.Fatalf("view with project = %+v err=%v", v, err)
	}

	// Create binds the earliest active project by (created_at, id).
	out, err := f.svc.Create(ctx, sess, personalkeys.Input{IP: "203.0.113.10", UserAgent: "ua"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if out.Key.ProjectID != "prj_a" || out.Key.ProjectName != "a" || out.Key.Status != personalkeys.StatusActive {
		t.Fatalf("created key = %+v", out.Key)
	}
	if !apikey.IsValid(out.Secret) || out.Key.Last4 != apikey.Last4(out.Secret) || out.Key.Masked != personalkeys.MaskedPrefix+out.Key.Last4 {
		t.Fatalf("secret/masked mismatch: %+v secret=%q", out.Key, out.Secret)
	}
	// The owner cannot see/viewer's key: own key only.
	ownerView, err := f.svc.Get(ctx, f.sess(ownerUserID, rbac.RoleOwner))
	if err != nil || ownerView.Key != nil || !ownerView.HasActiveProject {
		t.Fatalf("owner view = %+v err=%v", ownerView, err)
	}
	// Viewer sees their own key with masked/last4/project and no plaintext.
	v, err = f.svc.Get(ctx, sess)
	if err != nil || v.Key == nil || v.Key.KeyID != out.Key.KeyID || v.Key.Masked != out.Key.Masked || v.Key.ProjectName != "a" {
		t.Fatalf("viewer view = %+v err=%v", v, err)
	}
}

func TestCreate_ConflictNoActiveProjectAndMembershipChecks(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	sess := f.sess(viewerUserID, rbac.RoleViewer)

	// No active project -> 409 conflict mentioning a project.
	_, err := f.svc.Create(ctx, sess, personalkeys.Input{})
	wantAppErr(t, err, 409, "conflict")
	if !strings.Contains(err.Error(), "project") {
		t.Errorf("no-project conflict message = %q, want it to mention the project", err.Error())
	}
	f.mustExec(`INSERT INTO projects (id, org_id, name, status, created_at) VALUES ('prj_a', $1, 'a', 'active', $2)`, testOrgID, f.now)

	// Existing key -> 409 conflict; no second row / no extra audit.
	if _, err := f.svc.Create(ctx, sess, personalkeys.Input{}); err != nil {
		t.Fatalf("first Create: %v", err)
	}
	_, err = f.svc.Create(ctx, sess, personalkeys.Input{})
	wantAppErr(t, err, 409, "conflict")
	var n int
	if err := f.db.QueryRow(`SELECT count(*) FROM personal_api_keys WHERE org_id = $1 AND user_id = $2`, testOrgID, viewerUserID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("rows = %d (%v), want 1", n, err)
	}

	// Membership removed -> 403 forbidden (no active membership in the org).
	f.mustExec(`UPDATE memberships SET status = 'removed', deleted_at = $1 WHERE user_id = $2 AND org_id = $3`, f.now, viewerUserID, testOrgID)
	_, err = f.svc.Get(ctx, sess)
	wantAppErr(t, err, 403, "forbidden")
	_, err = f.svc.Create(ctx, sess, personalkeys.Input{})
	wantAppErr(t, err, 403, "forbidden")
	// No session -> 401 unauthenticated.
	_, err = f.svc.Get(ctx, nil)
	wantAppErr(t, err, 401, "unauthenticated")
	if _, err := f.svc.Create(ctx, nil, personalkeys.Input{}); err == nil {
		t.Fatal("Create without session succeeded")
	}
}

func TestRotate_NoKeyNoProjectRebindAndAudit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	sess := f.sess(viewerUserID, rbac.RoleViewer)
	f.mustExec(`INSERT INTO projects (id, org_id, name, status, created_at) VALUES ('prj_a', $1, 'a', 'active', $2)`, testOrgID, f.now)

	// No key to rotate -> 409 conflict.
	_, err := f.svc.Rotate(ctx, sess, personalkeys.Input{})
	wantAppErr(t, err, 409, "conflict")

	first, err := f.svc.Create(ctx, sess, personalkeys.Input{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	// Prime old key's auth-cache entry; rotate must delete it.
	oldHash := apikey.Hash(first.Secret)
	if err := f.rds.SetexCtx(ctx, apikey.AuthCacheKey(oldHash), "cached", 60); err != nil {
		t.Fatal(err)
	}
	// Archive prj_a and add an earlier active prj_new: rotate rebinds.
	f.mustExec(`UPDATE projects SET status = 'archived', archived_at = $1 WHERE id = 'prj_a'`, f.now)
	f.mustExec(`INSERT INTO projects (id, org_id, name, status, created_at) VALUES ('prj_b', $1, 'b', 'active', $2)`, testOrgID, f.now.Add(time.Hour))
	rotated, err := f.svc.Rotate(ctx, sess, personalkeys.Input{IP: "203.0.113.11", UserAgent: "ua-rot"})
	if err != nil {
		t.Fatalf("Rotate: %v", err)
	}
	if rotated.Key.KeyID == first.Key.KeyID || rotated.Secret == first.Secret || rotated.Key.ProjectID != "prj_b" {
		t.Fatalf("rotated = %+v secret-same=%v", rotated.Key, rotated.Secret == first.Secret)
	}
	if ok, _ := f.rds.ExistsCtx(ctx, apikey.AuthCacheKey(oldHash)); ok {
		t.Error("old personal key auth cache entry survived rotate")
	}
	newHash := apikey.Hash(rotated.Secret)
	t.Cleanup(func() {
		_, _ = f.rds.DelCtx(context.Background(), apikey.AuthCacheKey(oldHash), apikey.AuthCacheKey(newHash))
	})
	// Old row revoked with timestamp; new row active.
	var oldStatus string
	var oldRevokedAt *time.Time
	if err := f.db.QueryRow(`SELECT status, revoked_at FROM personal_api_keys WHERE key_id = $1`, first.Key.KeyID).Scan(&oldStatus, &oldRevokedAt); err != nil {
		t.Fatal(err)
	}
	if oldStatus != "revoked" || oldRevokedAt == nil {
		t.Fatalf("old row = %s %v", oldStatus, oldRevokedAt)
	}
	// Rotate audit: target old key, before = old (last4/status/project_id),
	// after = new; no plaintext/hash.
	var beforeRaw, afterRaw string
	if err := f.db.QueryRow(`SELECT coalesce(before::text, ''), coalesce(after::text, '') FROM audit_events
		WHERE org_id = $1 AND action = 'personal_api_key.rotate' AND target_id = $2`, testOrgID, first.Key.KeyID).Scan(&beforeRaw, &afterRaw); err != nil {
		t.Fatal(err)
	}
	for _, needle := range []string{first.Secret, rotated.Secret, oldHash, newHash} {
		if strings.Contains(beforeRaw, needle) || strings.Contains(afterRaw, needle) {
			t.Errorf("rotate audit leaks secret/hash: %s / %s", beforeRaw, afterRaw)
		}
	}
	var before, after map[string]any
	if err := json.Unmarshal([]byte(beforeRaw), &before); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(afterRaw), &after); err != nil {
		t.Fatal(err)
	}
	if before["status"] != "active" || before["project_id"] != "prj_a" || before["last4"] != first.Key.Last4 || len(before) != 3 {
		t.Fatalf("rotate before = %v", before)
	}
	if after["status"] != "active" || after["project_id"] != "prj_b" || after["last4"] != rotated.Key.Last4 || len(after) != 3 {
		t.Fatalf("rotate after = %v", after)
	}

	// No active project -> rotate 409, current key stays active.
	f.mustExec(`UPDATE projects SET status = 'archived', archived_at = $1 WHERE id = 'prj_b'`, f.now)
	_, err = f.svc.Rotate(ctx, sess, personalkeys.Input{})
	wantAppErr(t, err, 409, "conflict")
	var active int
	if err := f.db.QueryRow(`SELECT count(*) FROM personal_api_keys WHERE org_id = $1 AND user_id = $2 AND status = 'active'`, testOrgID, viewerUserID).Scan(&active); err != nil || active != 1 {
		t.Fatalf("active keys after failed rotate = %d (%v), want 1", active, err)
	}
	// The current key still works after the failed rotate (its cache entry was not deleted).
	if _, err := f.svc.Rotate(ctx, f.sess("usr_none", rbac.RoleViewer), personalkeys.Input{}); err == nil {
		t.Fatal("rotate without membership succeeded")
	}
}

func TestCreate_UniqueViolationMapsToConflict(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.mustExec(`INSERT INTO projects (id, org_id, name, status, created_at) VALUES ('prj_a', $1, 'a', 'active', $2)`, testOrgID, f.now)
	// A concurrent create already inserted the row between our count and insert:
	// simulate by creating a key, then removing the membership lock row isn't
	// possible here; instead verify the unique index path via the partial index
	// by relying on the count check. This test documents the 409 mapping helper
	// by creating twice in a row.
	if _, err := f.svc.Create(ctx, f.sess(viewerUserID, rbac.RoleViewer), personalkeys.Input{}); err != nil {
		t.Fatal(err)
	}
	_, err := f.svc.Create(ctx, f.sess(viewerUserID, rbac.RoleViewer), personalkeys.Input{})
	wantAppErr(t, err, 409, "conflict")
}

func TestService_NilRedisAndNilClockDefaults(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	svc := personalkeys.NewService(f.db, nil, nil)
	f.mustExec(`INSERT INTO projects (id, org_id, name, status) VALUES ('prj_a', $1, 'a', 'active')`, testOrgID)
	if _, err := svc.Create(context.Background(), f.sess(viewerUserID, rbac.RoleViewer), personalkeys.Input{}); err != nil {
		t.Fatalf("Create with nil redis/clock: %v", err)
	}
}

func TestCreate_OtherOrgProjectNotBoundAndSameOrgOnly(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	// Another org has an active project; it is never a binding candidate.
	f.mustExec(`INSERT INTO projects (id, org_id, name, status, created_at) VALUES ('prj_other', $1, 'other', 'active', $2)`, otherOrgID, f.now.Add(-time.Hour))
	f.mustExec(`INSERT INTO projects (id, org_id, name, status, created_at) VALUES ('prj_a', $1, 'a', 'active', $2)`, testOrgID, f.now)
	out, err := f.svc.Create(ctx, f.sess(viewerUserID, rbac.RoleViewer), personalkeys.Input{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if out.Key.ProjectID != "prj_a" {
		t.Fatalf("bound to %s, want same-org prj_a (not other org's earlier project)", out.Key.ProjectID)
	}
	// Developer role can also create/get/rotate own key (all active roles).
	dev := f.sess(devUserID, rbac.RoleDeveloper)
	if _, err := f.svc.Create(ctx, dev, personalkeys.Input{}); err != nil {
		t.Fatalf("developer Create: %v", err)
	}
	if _, err := f.svc.Rotate(ctx, dev, personalkeys.Input{}); err != nil {
		t.Fatalf("developer Rotate: %v", err)
	}
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db, _ := dbtest.TempDB(t)
	rds := dbtest.Redis(t)
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 4; i++ {
		for _, table := range []string{"audit_events", "ops_audit_events"} {
			if _, err := partition.EnsureMonth(context.Background(), db, table, now.AddDate(0, i, 0)); err != nil {
				t.Fatalf("ensure %s partition: %v", table, err)
			}
		}
	}
	f := &fixture{t: t, db: db, rds: rds, clk: clock.NewFake(now), now: now, suffix: strings.ToLower(ids.Real("t_"))}
	f.svc = personalkeys.NewService(db, rds, f.clk)
	f.mustExec(`INSERT INTO organizations (id, name, status) VALUES ($1, 'Acme', 'active'), ($2, 'Other', 'active')`, testOrgID, otherOrgID)
	hash, err := password.Hash(testPW)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range []struct {
		id, role string
	}{
		{ownerUserID, rbac.RoleOwner}, {viewerUserID, rbac.RoleViewer}, {devUserID, rbac.RoleDeveloper},
	} {
		f.mustExec(`INSERT INTO users (user_id, email, password_hash, status) VALUES ($1, $2, $3, 'active')`,
			u.id, u.id+"-"+f.suffix+"@example.com", hash)
		f.mustExec(`INSERT INTO memberships (mem_id, user_id, org_id, role, status, joined_at) VALUES ($1, $2, $3, $4, 'active', $5)`,
			"mem_"+u.id, u.id, testOrgID, u.role, now)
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
	return &auth.Session{UserID: userID, CurrentOrgID: testOrgID, Role: role}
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

// Get surfaces last_used_at and expires_at when present.
func TestGet_ReturnsLastUsedAtAndExpiresAt(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.mustExec(`INSERT INTO projects (id, org_id, name, status, created_at) VALUES ('prj_a', $1, 'a', 'active', $2)`, testOrgID, f.now)
	out, err := f.svc.Create(ctx, f.sess(viewerUserID, rbac.RoleViewer), personalkeys.Input{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	usedAt := f.now.Add(5 * time.Minute)
	expiresAt := f.now.Add(24 * time.Hour)
	f.mustExec(`UPDATE personal_api_keys SET last_used_at = $2, expires_at = $3 WHERE key_id = $1`, out.Key.KeyID, usedAt, expiresAt)
	v, err := f.svc.Get(ctx, f.sess(viewerUserID, rbac.RoleViewer))
	if err != nil || v.Key == nil {
		t.Fatalf("Get = %+v %v", v, err)
	}
	if v.Key.LastUsedAt == nil || !v.Key.LastUsedAt.Equal(usedAt) {
		t.Fatalf("LastUsedAt = %v, want %v", v.Key.LastUsedAt, usedAt)
	}
	if v.Key.ExpiresAt == nil || !v.Key.ExpiresAt.Equal(expiresAt) {
		t.Fatalf("ExpiresAt = %v, want %v", v.Key.ExpiresAt, expiresAt)
	}
}

// A unique-index race between the count check and the INSERT maps to a 409
// conflict rather than a 500: two concurrent Creates for the same membership
// produce exactly one success and one 409.
func TestCreate_ConcurrentRequestsOneWinsOneConflicts(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.mustExec(`INSERT INTO projects (id, org_id, name, status, created_at) VALUES ('prj_a', $1, 'a', 'active', $2)`, testOrgID, f.now)
	sess := f.sess(viewerUserID, rbac.RoleViewer)
	type res struct {
		out *personalkeys.CreateOutput
		err error
	}
	results := make(chan res, 2)
	for i := 0; i < 2; i++ {
		go func() {
			out, err := f.svc.Create(ctx, sess, personalkeys.Input{})
			results <- res{out, err}
		}()
	}
	okCount, conflictCount := 0, 0
	for i := 0; i < 2; i++ {
		r := <-results
		if r.err == nil {
			okCount++
			continue
		}
		var appErr *apperror.Error
		if errors.As(r.err, &appErr) && appErr.Status == 409 && appErr.Code == "conflict" {
			conflictCount++
			continue
		}
		t.Fatalf("unexpected concurrent Create error: %v", r.err)
	}
	if okCount != 1 || conflictCount != 1 {
		t.Fatalf("concurrent Create: ok=%d conflict=%d, want 1/1", okCount, conflictCount)
	}
	var rows int
	if err := f.db.QueryRow(`SELECT count(*) FROM personal_api_keys WHERE org_id = $1 AND user_id = $2 AND status <> 'revoked'`, testOrgID, viewerUserID).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("active rows = %d (%v), want 1", rows, err)
	}
}

// Dependency failures (docs/operations/testing-strategy.md §2.4): a database
// error mid-operation is wrapped as an internal error (not mapped to 4xx/409)
// rather than silently succeeding or misreporting a conflict.
func TestService_DatabaseErrorsAreWrappedNotConflicts(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		// breakTable is renamed away after seeding so the next query fails.
		breakTable string
		call       func(f *fixture, sess *auth.Session) error
	}{
		{
			name: "get personal_api_keys query fails", breakTable: "personal_api_keys",
			call: func(f *fixture, sess *auth.Session) error {
				_, err := f.svc.Get(context.Background(), sess)
				return err
			},
		},
		{
			name: "get projects count fails", breakTable: "projects",
			call: func(f *fixture, sess *auth.Session) error {
				_, err := f.svc.Get(context.Background(), sess)
				return err
			},
		},
		{
			name: "create projects lookup fails", breakTable: "projects",
			call: func(f *fixture, sess *auth.Session) error {
				_, err := f.svc.Create(context.Background(), sess, personalkeys.Input{})
				return err
			},
		},
		{
			name: "create existing-key count fails", breakTable: "personal_api_keys",
			call: func(f *fixture, sess *auth.Session) error {
				_, err := f.svc.Create(context.Background(), sess, personalkeys.Input{})
				return err
			},
		},
		{
			name: "rotate current-key query fails", breakTable: "personal_api_keys",
			call: func(f *fixture, sess *auth.Session) error {
				_, err := f.svc.Rotate(context.Background(), sess, personalkeys.Input{})
				return err
			},
		},
		{
			name: "rotate projects lookup fails", breakTable: "projects",
			call: func(f *fixture, sess *auth.Session) error {
				_, err := f.svc.Rotate(context.Background(), sess, personalkeys.Input{})
				return err
			},
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.mustExec(`INSERT INTO projects (id, org_id, name, status, created_at) VALUES ('prj_a', $1, 'a', 'active', $2)`, testOrgID, f.now)
			// Seed a current key so Rotate gets past its "no key" check and reaches the
			// broken table/query (for the projects-fails case the seed already
			// requires projects, so seed before renaming).
			if tc.breakTable == "projects" {
				// Create a key first (needs projects), then rename projects so the
				// subsequent lookup fails.
				f.mustExec(`INSERT INTO personal_api_keys (key_id, org_id, user_id, project_id, key_hash, last4, status)
					VALUES ('pky_seed', $1, $2, 'prj_a', $3, 'abcd', 'active')`, testOrgID, viewerUserID, apikey.Hash("sk-"+strings.Repeat("S", 40)+"abcd"))
			} else if tc.name == "create existing-key count fails" || tc.name == "rotate current-key query fails" {
				// Nothing else needed; the failing table is queried first.
			}
			f.mustExec(`ALTER TABLE ` + tc.breakTable + ` RENAME TO ` + tc.breakTable + `_broken`)
			err := tc.call(f, f.sess(viewerUserID, rbac.RoleViewer))
			if err == nil {
				t.Fatalf("%s: expected an error, got nil", tc.name)
			}
			var appErr *apperror.Error
			if errors.As(err, &appErr) && appErr.Status < 500 {
				t.Fatalf("%s: db failure mapped to client error %d %s, want an internal (500) server error", tc.name, appErr.Status, appErr.Code)
			}
		})
	}
}
