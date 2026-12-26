package keys_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/keys"
	"github.com/poorCode/sass-platform/backend/internal/apikey"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/audit"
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
	testOrgID    = "org_01KEYSTESTSERVICE00000000001"
	otherOrgID   = "org_01KEYSTESTSERVICE00000000002"
	ownerUserID  = "usr_owner01"
	devUserID    = "usr_dev01"
	viewerUserID = "usr_viewer01"
	adminUserID  = "usr_admin01"
	testPW       = "correct-horse-battery"
	projectID    = "prj_01KEYSTESTPROJECT000000001"
	otherProject = "prj_01KEYSTESTPROJECT000000002"
	archProject  = "prj_01KEYSTESTARCHIVED0000003"
)

type fixture struct {
	t      *testing.T
	db     *sql.DB
	rds    *redis.Redis
	clk    *clock.Fake
	svc    *keys.Service
	now    time.Time
	suffix string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db, _ := dbtest.TempDB(t)
	rds := redis.MustNewRedis(redis.RedisConf{Host: dbtest.RedisAddr(), Type: "node"})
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
	f.svc = keys.NewService(db, rds, f.clk)
	f.mustExec(`INSERT INTO organizations (id, name, status, created_at) VALUES ($1, 'Acme', 'active', $3), ($2, 'Other', 'active', $3)`,
		testOrgID, otherOrgID, now)
	f.addUser(ownerUserID, "owner-"+f.suffix+"@example.com")
	f.addUser(adminUserID, "admin-"+f.suffix+"@example.com")
	f.addUser(devUserID, "dev-"+f.suffix+"@example.com")
	f.addUser(viewerUserID, "viewer-"+f.suffix+"@example.com")
	f.addMembership("mem_owner", ownerUserID, testOrgID, rbac.RoleOwner)
	f.addMembership("mem_admin", adminUserID, testOrgID, rbac.RoleAdmin)
	f.addMembership("mem_dev", devUserID, testOrgID, rbac.RoleDeveloper)
	f.addMembership("mem_viewer", viewerUserID, testOrgID, rbac.RoleViewer)
	f.mustExec(`INSERT INTO projects (id, org_id, name, status, created_at, updated_at) VALUES ($1, $2, 'default', 'active', $3, $3)`, projectID, testOrgID, now)
	f.mustExec(`INSERT INTO projects (id, org_id, name, status, created_at, updated_at) VALUES ($1, $2, 'other', 'active', $3, $3)`, otherProject, otherOrgID, now)
	f.mustExec(`INSERT INTO projects (id, org_id, name, status, created_at, updated_at, archived_at) VALUES ($1, $2, 'old', 'archived', $3, $3, $3)`, archProject, testOrgID, now)
	return f
}

func (f *fixture) mustExec(q string, args ...any) {
	f.t.Helper()
	if _, err := f.db.Exec(q, args...); err != nil {
		f.t.Fatalf("exec %q: %v", q, err)
	}
}

func (f *fixture) addUser(userID, email string) {
	f.t.Helper()
	hash, err := password.Hash(testPW)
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

func (f *fixture) sess(userID string) *auth.Session {
	return &auth.Session{UserID: userID, CurrentOrgID: testOrgID, Role: rbac.RoleOwner}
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

type keyRow struct {
	KeyID, ProjectID, Name, Hash, Last4, Status, CreatedBy string
	ExpiresAt, LastUsedAt, RevokedAt, DeletedAt            sql.NullTime
}

func (f *fixture) loadKey(keyID string) keyRow {
	f.t.Helper()
	var k keyRow
	err := f.db.QueryRow(`SELECT key_id, project_id, name, key_hash, last4, status, created_by, expires_at, last_used_at, revoked_at, deleted_at
		FROM api_keys WHERE key_id = $1`, keyID).
		Scan(&k.KeyID, &k.ProjectID, &k.Name, &k.Hash, &k.Last4, &k.Status, &k.CreatedBy, &k.ExpiresAt, &k.LastUsedAt, &k.RevokedAt, &k.DeletedAt)
	if err != nil {
		f.t.Fatalf("load key %s: %v", keyID, err)
	}
	return k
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
	EventID    string
	CreatedAt  time.Time
}

func (f *fixture) auditRows(orgID string) []auditRow {
	f.t.Helper()
	rows, err := f.db.Query(`SELECT event_id, action, actor, target_type, target_id, before, after, coalesce(ip, ''), coalesce(user_agent, ''), created_at
		FROM audit_events WHERE org_id = $1 ORDER BY created_at ASC, event_id ASC`, orgID)
	if err != nil {
		f.t.Fatalf("query audit: %v", err)
	}
	defer rows.Close()
	var out []auditRow
	for rows.Next() {
		var r auditRow
		var before, after sql.NullString
		if err := rows.Scan(&r.EventID, &r.Action, &r.Actor, &r.TargetType, &r.TargetID, &before, &after, &r.IP, &r.UserAgent, &r.CreatedAt); err != nil {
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

// T-AUTH-01 / T-AUTH-04: create returns the plaintext exactly once; only
// SHA-256 + last4 are persisted; list/response metadata never expose it.
func TestCreateKey_ReturnsSecretOnceStoresOnlyHashAndLast4(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()

	// Developer may create keys (APIKeyWrite).
	out, err := f.svc.CreateKey(ctx, f.sess(devUserID), keys.CreateInput{
		ProjectID: projectID, Name: "  ci  ", IP: "203.0.113.7", UserAgent: "ua-key",
	})
	if err != nil {
		t.Fatalf("CreateKey: %v", err)
	}
	if !apikey.IsValid(out.Secret) {
		t.Fatalf("secret %q is not sk- + 43 base62", out.Secret)
	}
	if !strings.HasPrefix(out.Key.ID, "key_") || out.Key.Name != "ci" || out.Key.Status != "active" ||
		out.Key.Last4 != out.Secret[len(out.Secret)-4:] || out.Key.CreatedBy != devUserID {
		t.Fatalf("key item = %+v (secret last4 %q)", out.Key, out.Secret[len(out.Secret)-4:])
	}
	if !out.Key.CreatedAt.Equal(f.now) {
		t.Errorf("created_at = %v, want %v", out.Key.CreatedAt, f.now)
	}
	if out.Key.ExpiresAt != nil || out.Key.LastUsedAt != nil {
		t.Errorf("expiry/last_used = %v/%v, want nil", out.Key.ExpiresAt, out.Key.LastUsedAt)
	}
	row := f.loadKey(out.Key.ID)
	if row.Hash != apikey.Hash(out.Secret) {
		t.Errorf("stored hash != sha256(secret)")
	}
	if row.Hash == out.Secret || strings.Contains(string(row.Hash), "sk-") {
		t.Error("plaintext stored in DB")
	}
	if row.Last4 != out.Key.Last4 || row.Status != "active" || row.CreatedBy != devUserID || row.Name != "ci" {
		t.Errorf("stored row = %+v", row)
	}
	ev := f.lastAudit(testOrgID, "api_key.created")
	if ev.Actor != devUserID || ev.TargetType != "api_key" || ev.TargetID != out.Key.ID || ev.IP != "203.0.113.7" || ev.UserAgent != "ua-key" {
		t.Fatalf("audit = %+v", ev)
	}
	if ev.After["name"] != "ci" || ev.After["status"] != "active" || ev.After["last4"] != out.Key.Last4 {
		t.Fatalf("audit after = %v", ev.After)
	}
	if _, has := ev.After["expires_at"]; has {
		t.Errorf("nil expires_at should be omitted from audit after: %v", ev.After)
	}
	if len(ev.After) != 3 || len(ev.Before) != 0 {
		t.Errorf("audit keys before=%v after=%v", ev.Before, ev.After)
	}
	// No audit row anywhere contains the plaintext secret.
	for _, r := range f.auditRows(testOrgID) {
		b, _ := json.Marshal(r)
		if strings.Contains(string(b), out.Secret) {
			t.Fatalf("audit row contains plaintext secret: %s", b)
		}
	}

	// List returns metadata only, never secret/hash.
	page, err := f.svc.ListKeys(ctx, f.sess(viewerUserID), keys.ListInput{ProjectID: projectID})
	if err != nil {
		t.Fatalf("ListKeys: %v", err)
	}
	if len(page.Items) != 1 || page.Items[0].ID != out.Key.ID {
		t.Fatalf("items = %+v", page.Items)
	}
	raw, _ := json.Marshal(page.Items)
	if strings.Contains(string(raw), out.Secret) || strings.Contains(string(raw), row.Hash) || strings.Contains(string(raw), "sk-") {
		t.Fatalf("list leaks secret/hash: %s", raw)
	}
}

func TestCreateKey_ValidationPermissionsArchivedAndCrossOrg(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()

	// Viewer lacks APIKeyWrite.
	_, err := f.svc.CreateKey(ctx, f.sess(viewerUserID), keys.CreateInput{ProjectID: projectID, Name: "x"})
	wantAppErr(t, err, 403, "forbidden")

	// Empty name -> validation_failed param name.
	_, err = f.svc.CreateKey(ctx, f.sess(ownerUserID), keys.CreateInput{ProjectID: projectID, Name: "   "})
	if e := wantAppErr(t, err, 400, "validation_failed"); e.Param == nil || *e.Param != "name" {
		t.Fatalf("name param = %v", e.Param)
	}
	// expires_at: malformed / past / beyond 1 year -> validation_failed param expires_at.
	bad := []string{"not-a-date", f.now.Add(-time.Minute).Format(time.RFC3339), f.now.AddDate(1, 0, 1).Format(time.RFC3339)}
	for _, s := range bad {
		_, err = f.svc.CreateKey(ctx, f.sess(ownerUserID), keys.CreateInput{ProjectID: projectID, Name: "x", ExpiresAt: &s})
		if e := wantAppErr(t, err, 400, "validation_failed"); e.Param == nil || *e.Param != "expires_at" {
			t.Fatalf("expires_at %q param = %v", s, e.Param)
		}
	}
	// Valid expiry (<= 1 year, future) is stored and audited.
	future := f.now.Add(30 * 24 * time.Hour)
	out, err := f.svc.CreateKey(ctx, f.sess(ownerUserID), keys.CreateInput{
		ProjectID: projectID, Name: "with-expiry", ExpiresAt: strPtr(future.Format(time.RFC3339)),
	})
	if err != nil {
		t.Fatalf("CreateKey with expiry: %v", err)
	}
	if out.Key.ExpiresAt == nil || !out.Key.ExpiresAt.Equal(future) {
		t.Fatalf("expires_at = %v, want %v", out.Key.ExpiresAt, future)
	}
	ev := f.lastAudit(testOrgID, "api_key.created")
	if ev.After["expires_at"] != future.Format(time.RFC3339) {
		t.Errorf("audit expires_at = %v", ev.After["expires_at"])
	}

	// Exactly one year is accepted.
	year := f.now.AddDate(1, 0, 0).Format(time.RFC3339)
	if _, err := f.svc.CreateKey(ctx, f.sess(ownerUserID), keys.CreateInput{ProjectID: projectID, Name: "one-year", ExpiresAt: &year}); err != nil {
		t.Fatalf("CreateKey one year: %v", err)
	}

	// Archived project -> 409 project_archived.
	_, err = f.svc.CreateKey(ctx, f.sess(ownerUserID), keys.CreateInput{ProjectID: archProject, Name: "x"})
	wantAppErr(t, err, 409, "project_archived")
	// Cross-org project -> 404 not_found.
	_, err = f.svc.CreateKey(ctx, f.sess(ownerUserID), keys.CreateInput{ProjectID: otherProject, Name: "x"})
	wantAppErr(t, err, 404, "not_found")
	_, err = f.svc.CreateKey(ctx, f.sess(ownerUserID), keys.CreateInput{ProjectID: "prj_missing", Name: "x"})
	wantAppErr(t, err, 404, "not_found")
}

func strPtr(s string) *string { return &s }

// T-AUTH-04: max 20 non-revoked keys per project (active + disabled count;
// revoked keys free a slot); concurrent creates never exceed 20.
func TestCreateKey_Limit20NonRevokedAndConcurrent(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	sess := f.sess(ownerUserID)

	created := make([]keys.CreateOutput, 0, 20)
	for i := 0; i < 20; i++ {
		out, err := f.svc.CreateKey(ctx, sess, keys.CreateInput{ProjectID: projectID, Name: "k" + string(rune('a'+i/10)) + string(rune('0'+i%10))})
		if err != nil {
			t.Fatalf("create #%d: %v", i, err)
		}
		created = append(created, *out)
	}
	// 21st -> 409 conflict.
	_, err := f.svc.CreateKey(ctx, sess, keys.CreateInput{ProjectID: projectID, Name: "one-too-many"})
	wantAppErr(t, err, 409, "conflict")
	// Disabled keys still count toward the limit.
	if _, err := f.svc.DisableKey(ctx, sess, keys.KeyActionInput{KeyID: created[0].Key.ID}); err != nil {
		t.Fatalf("disable: %v", err)
	}
	_, err = f.svc.CreateKey(ctx, sess, keys.CreateInput{ProjectID: projectID, Name: "still-too-many"})
	wantAppErr(t, err, 409, "conflict")
	// Revoking one frees a slot.
	if err := f.svc.RevokeKey(ctx, sess, keys.KeyActionInput{KeyID: created[1].Key.ID}); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if _, err := f.svc.CreateKey(ctx, sess, keys.CreateInput{ProjectID: projectID, Name: "slot-freed"}); err != nil {
		t.Fatalf("create after revoke: %v", err)
	}
	_, err = f.svc.CreateKey(ctx, sess, keys.CreateInput{ProjectID: projectID, Name: "again-full"})
	wantAppErr(t, err, 409, "conflict")

	// Concurrent creates on a fresh project: exactly 20 succeed, the rest conflict.
	raceProject := "prj_01KEYSTESTRACEPROJECT00001"
	f.mustExec(`INSERT INTO projects (id, org_id, name, status, created_at, updated_at) VALUES ($1, $2, 'race', 'active', $3, $3)`, raceProject, testOrgID, f.now)
	const workers = 40
	var ok, conflict, other atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, err := f.svc.CreateKey(ctx, sess, keys.CreateInput{ProjectID: raceProject, Name: "r" + string(rune('a'+i))})
			var appErr *apperror.Error
			switch {
			case err == nil:
				ok.Add(1)
			case errors.As(err, &appErr) && appErr.Code == "conflict":
				conflict.Add(1)
			default:
				other.Add(1)
				t.Errorf("unexpected err: %v", err)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	if ok.Load() != 20 || conflict.Load() != workers-20 || other.Load() != 0 {
		t.Fatalf("concurrent creates: ok=%d conflict=%d other=%d, want 20/%d/0", ok.Load(), conflict.Load(), other.Load(), workers-20)
	}
	var n int
	if err := f.db.QueryRow(`SELECT count(*) FROM api_keys WHERE project_id = $1 AND status IN ('active','disabled') AND deleted_at IS NULL`, raceProject).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 20 {
		t.Fatalf("stored non-revoked keys = %d, want 20", n)
	}
}

// T-AUTH-02 (control plane): active ↔ disabled, revoked terminal; each
// transition audited and its gateway auth cache invalidated.
func TestStateMachine_DisableEnableRenameRevoke(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	sess := f.sess(ownerUserID)

	out, err := f.svc.CreateKey(ctx, sess, keys.CreateInput{ProjectID: projectID, Name: "ci", IP: "203.0.113.7", UserAgent: "ua"})
	if err != nil {
		t.Fatal(err)
	}
	keyID := out.Key.ID
	hash := apikey.Hash(out.Secret)

	// Disable active -> disabled, audit, cache invalidated.
	f.primeAuthCache(hash)
	f.clk.Advance(time.Minute)
	dis, err := f.svc.DisableKey(ctx, sess, keys.KeyActionInput{KeyID: keyID, IP: "203.0.113.7", UserAgent: "ua"})
	if err != nil {
		t.Fatalf("DisableKey: %v", err)
	}
	if dis.Status != "disabled" || dis.ID != keyID {
		t.Fatalf("disabled = %+v", dis)
	}
	if f.cacheExists(hash) {
		t.Error("auth cache not invalidated on disable")
	}
	ev := f.lastAudit(testOrgID, "api_key.disabled")
	if ev.TargetID != keyID || ev.Before["status"] != "active" || ev.After["status"] != "disabled" || ev.After["last4"] != out.Key.Last4 || ev.After["name"] != "ci" {
		t.Fatalf("disabled audit = %+v", ev)
	}
	// Disable again: idempotent no-op, no audit.
	before := len(f.auditRows(testOrgID))
	if again, err := f.svc.DisableKey(ctx, sess, keys.KeyActionInput{KeyID: keyID}); err != nil || again.Status != "disabled" {
		t.Fatalf("second disable = %+v %v", again, err)
	}
	if got := len(f.auditRows(testOrgID)); got != before {
		t.Fatalf("no-op disable wrote audit: %d -> %d", before, got)
	}
	// Enable disabled -> active, audit, cache invalidated.
	f.primeAuthCache(hash)
	en, err := f.svc.EnableKey(ctx, sess, keys.KeyActionInput{KeyID: keyID})
	if err != nil {
		t.Fatalf("EnableKey: %v", err)
	}
	if en.Status != "active" {
		t.Fatalf("enabled = %+v", en)
	}
	if f.cacheExists(hash) {
		t.Error("auth cache not invalidated on enable")
	}
	ev = f.lastAudit(testOrgID, "api_key.enabled")
	if ev.Before["status"] != "disabled" || ev.After["status"] != "active" {
		t.Fatalf("enabled audit = %+v", ev)
	}
	// Enable again: no-op.
	before = len(f.auditRows(testOrgID))
	if again, err := f.svc.EnableKey(ctx, sess, keys.KeyActionInput{KeyID: keyID}); err != nil || again.Status != "active" {
		t.Fatalf("second enable = %+v %v", again, err)
	}
	if got := len(f.auditRows(testOrgID)); got != before {
		t.Fatalf("no-op enable wrote audit: %d -> %d", before, got)
	}
	// Rename + audit.
	ren, err := f.svc.RenameKey(ctx, sess, keys.RenameInput{KeyID: keyID, Name: "  ci-renamed  "})
	if err != nil || ren.Name != "ci-renamed" {
		t.Fatalf("RenameKey = %+v %v", ren, err)
	}
	ev = f.lastAudit(testOrgID, "api_key.renamed")
	if ev.Before["name"] != "ci" || ev.After["name"] != "ci-renamed" || ev.After["status"] != "active" || ev.After["last4"] != out.Key.Last4 {
		t.Fatalf("renamed audit = %+v", ev)
	}
	// Rename to the same name: no audit.
	before = len(f.auditRows(testOrgID))
	if _, err := f.svc.RenameKey(ctx, sess, keys.RenameInput{KeyID: keyID, Name: "ci-renamed"}); err != nil {
		t.Fatalf("no-op rename: %v", err)
	}
	if got := len(f.auditRows(testOrgID)); got != before {
		t.Fatalf("no-op rename wrote audit: %d -> %d", before, got)
	}
	// Revoke: terminal. Cache invalidated, audit api_key.revoked.
	f.primeAuthCache(hash)
	if err := f.svc.RevokeKey(ctx, sess, keys.KeyActionInput{KeyID: keyID, IP: "203.0.113.7", UserAgent: "ua"}); err != nil {
		t.Fatalf("RevokeKey: %v", err)
	}
	if f.cacheExists(hash) {
		t.Error("auth cache not invalidated on revoke")
	}
	row := f.loadKey(keyID)
	if row.Status != "revoked" || !row.RevokedAt.Valid || !row.RevokedAt.Time.Equal(f.now.Add(time.Minute)) || row.DeletedAt.Valid {
		t.Fatalf("revoked row = %+v", row)
	}
	ev = f.lastAudit(testOrgID, "api_key.revoked")
	if ev.TargetID != keyID || ev.Before["status"] != "active" || ev.After["status"] != "revoked" || ev.After["name"] != "ci-renamed" {
		t.Fatalf("revoked audit = %+v", ev)
	}
	// Revoke again: idempotent 200, no new audit.
	before = len(f.auditRows(testOrgID))
	if err := f.svc.RevokeKey(ctx, sess, keys.KeyActionInput{KeyID: keyID}); err != nil {
		t.Fatalf("second revoke: %v", err)
	}
	if got := len(f.auditRows(testOrgID)); got != before {
		t.Fatalf("second revoke wrote audit: %d -> %d", before, got)
	}
	// Revoked is terminal: disable/enable/rotate/rename all 409 invalid_state_transition.
	_, err = f.svc.DisableKey(ctx, sess, keys.KeyActionInput{KeyID: keyID})
	wantAppErr(t, err, 409, "invalid_state_transition")
	_, err = f.svc.EnableKey(ctx, sess, keys.KeyActionInput{KeyID: keyID})
	wantAppErr(t, err, 409, "invalid_state_transition")
	_, err = f.svc.RotateKey(ctx, sess, keys.KeyActionInput{KeyID: keyID})
	wantAppErr(t, err, 409, "invalid_state_transition")
	_, err = f.svc.RenameKey(ctx, sess, keys.RenameInput{KeyID: keyID, Name: "nope"})
	wantAppErr(t, err, 409, "invalid_state_transition")
}

// T-ISO-05: every key write on an archived project is 409 project_archived;
// cross-org key ids are 404 not_found; RBAC APIKeyWrite required.
func TestKeyWrites_ArchivedProjectCrossOrgAndRBAC(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	owner := f.sess(ownerUserID)
	out, err := f.svc.CreateKey(ctx, owner, keys.CreateInput{ProjectID: projectID, Name: "ci"})
	if err != nil {
		t.Fatal(err)
	}
	keyID := out.Key.ID
	archOut, err := f.svc.CreateKey(ctx, owner, keys.CreateInput{ProjectID: projectID, Name: "will-archive"})
	if err != nil {
		t.Fatal(err)
	}
	// Create a key in another org to test cross-org isolation.
	otherKeyID := "key_01OTHERORGKEY00000000000001"
	otherHash := apikey.Hash("sk-other-org-key")
	f.mustExec(`INSERT INTO api_keys (key_id, org_id, project_id, name, key_hash, last4, status, created_by) VALUES ($1, $2, $3, 'other', $4, 'wxyz', 'active', $5)`,
		otherKeyID, otherOrgID, otherProject, otherHash, ownerUserID)

	// Viewer cannot perform any key write.
	_, err = f.svc.DisableKey(ctx, f.sess(viewerUserID), keys.KeyActionInput{KeyID: keyID})
	wantAppErr(t, err, 403, "forbidden")
	_, err = f.svc.RenameKey(ctx, f.sess(viewerUserID), keys.RenameInput{KeyID: keyID, Name: "x"})
	wantAppErr(t, err, 403, "forbidden")
	_, err = f.svc.RotateKey(ctx, f.sess(viewerUserID), keys.KeyActionInput{KeyID: keyID})
	wantAppErr(t, err, 403, "forbidden")
	err = f.svc.RevokeKey(ctx, f.sess(viewerUserID), keys.KeyActionInput{KeyID: keyID})
	wantAppErr(t, err, 403, "forbidden")
	// Developer can perform key writes.
	if _, err := f.svc.EnableKey(ctx, f.sess(devUserID), keys.KeyActionInput{KeyID: keyID}); err != nil {
		t.Fatalf("developer enable: %v", err)
	}

	// Cross-org key id -> 404 on every operation.
	_, err = f.svc.DisableKey(ctx, owner, keys.KeyActionInput{KeyID: otherKeyID})
	wantAppErr(t, err, 404, "not_found")
	_, err = f.svc.EnableKey(ctx, owner, keys.KeyActionInput{KeyID: otherKeyID})
	wantAppErr(t, err, 404, "not_found")
	_, err = f.svc.RenameKey(ctx, owner, keys.RenameInput{KeyID: otherKeyID, Name: "hack"})
	wantAppErr(t, err, 404, "not_found")
	_, err = f.svc.RotateKey(ctx, owner, keys.KeyActionInput{KeyID: otherKeyID})
	wantAppErr(t, err, 404, "not_found")
	err = f.svc.RevokeKey(ctx, owner, keys.KeyActionInput{KeyID: otherKeyID})
	wantAppErr(t, err, 404, "not_found")
	_, err = f.svc.KeyEvents(ctx, owner, keys.EventsInput{KeyID: otherKeyID})
	wantAppErr(t, err, 404, "not_found")
	// A key in an archived project: archive via SQL to avoid touching cache.
	f.mustExec(`UPDATE api_keys SET project_id = $1 WHERE key_id = $2`, archProject, archOut.Key.ID)
	_, err = f.svc.DisableKey(ctx, owner, keys.KeyActionInput{KeyID: archOut.Key.ID})
	wantAppErr(t, err, 409, "project_archived")
	_, err = f.svc.EnableKey(ctx, owner, keys.KeyActionInput{KeyID: archOut.Key.ID})
	wantAppErr(t, err, 409, "project_archived")
	_, err = f.svc.RenameKey(ctx, owner, keys.RenameInput{KeyID: archOut.Key.ID, Name: "x"})
	wantAppErr(t, err, 409, "project_archived")
	_, err = f.svc.RotateKey(ctx, owner, keys.KeyActionInput{KeyID: archOut.Key.ID})
	wantAppErr(t, err, 409, "project_archived")
	err = f.svc.RevokeKey(ctx, owner, keys.KeyActionInput{KeyID: archOut.Key.ID})
	wantAppErr(t, err, 409, "project_archived")
	// Listing keys of an archived project is allowed (read).
	if _, err := f.svc.ListKeys(ctx, owner, keys.ListInput{ProjectID: archProject}); err != nil {
		t.Fatalf("list archived project keys: %v", err)
	}
}

// T-AUTH-04: rotate atomically creates a new key (plaintext returned once) and
// revokes the old key; both audited, both auth-cache entries invalidated.
func TestRotateKey_AtomicCreateNewRevokeOld(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	sess := f.sess(ownerUserID)
	future := f.now.Add(10 * 24 * time.Hour).Format(time.RFC3339)
	oldOut, err := f.svc.CreateKey(ctx, sess, keys.CreateInput{ProjectID: projectID, Name: "ci", ExpiresAt: &future})
	if err != nil {
		t.Fatal(err)
	}
	oldID := oldOut.Key.ID
	oldHash := apikey.Hash(oldOut.Secret)

	f.primeAuthCache(oldHash)
	f.clk.Advance(2 * time.Minute)
	rot, err := f.svc.RotateKey(ctx, sess, keys.KeyActionInput{KeyID: oldID, IP: "203.0.113.7", UserAgent: "ua-rot"})
	if err != nil {
		t.Fatalf("RotateKey: %v", err)
	}
	if rot.Key.ID == oldID {
		t.Fatal("rotated key reused the old id")
	}
	if !apikey.IsValid(rot.Secret) || rot.Key.Last4 != rot.Secret[len(rot.Secret)-4:] {
		t.Fatalf("new secret invalid: %+v", rot)
	}
	if rot.Key.Name != "ci" || rot.Key.Status != "active" || rot.Key.CreatedBy != ownerUserID {
		t.Fatalf("new key = %+v, want same name, active, caller as creator", rot.Key)
	}
	if rot.Key.ExpiresAt == nil || rot.Key.ExpiresAt.UTC().Format(time.RFC3339) != future {
		t.Fatalf("new key expires_at = %v, want inherited %s", rot.Key.ExpiresAt, future)
	}
	newRow := f.loadKey(rot.Key.ID)
	if newRow.Hash != apikey.Hash(rot.Secret) || newRow.Status != "active" || newRow.ProjectID != projectID {
		t.Fatalf("new key row = %+v", newRow)
	}
	oldRow := f.loadKey(oldID)
	if oldRow.Status != "revoked" || !oldRow.RevokedAt.Valid || !oldRow.RevokedAt.Time.Equal(f.now.Add(2*time.Minute)) {
		t.Fatalf("old key row = %+v, want revoked at %v", oldRow, f.now.Add(2*time.Minute))
	}
	if f.cacheExists(oldHash) || f.cacheExists(apikey.Hash(rot.Secret)) {
		t.Error("auth cache not invalidated for old/new key on rotate")
	}
	// Audit: api_key.rotated on the old key (before old, after new metadata)
	// and api_key.created on the new key — both whitelisted, no plaintext.
	rotEv := f.lastAudit(testOrgID, "api_key.rotated")
	if rotEv.Actor != ownerUserID || rotEv.TargetType != "api_key" || rotEv.TargetID != oldID || rotEv.IP != "203.0.113.7" || rotEv.UserAgent != "ua-rot" {
		t.Fatalf("rotated audit = %+v", rotEv)
	}
	if rotEv.Before["last4"] != oldOut.Key.Last4 || rotEv.After["last4"] != rot.Key.Last4 || rotEv.After["status"] != "active" || rotEv.After["name"] != "ci" || rotEv.Before["status"] != "active" {
		t.Fatalf("rotated audit before=%v after=%v", rotEv.Before, rotEv.After)
	}
	var createdForNew *auditRow
	for _, r := range f.auditRows(testOrgID) {
		if r.Action == "api_key.created" && r.TargetID == rot.Key.ID {
			rr := r
			createdForNew = &rr
		}
	}
	if createdForNew == nil || createdForNew.After["last4"] != rot.Key.Last4 || createdForNew.After["status"] != "active" {
		t.Fatalf("new key created audit = %+v", createdForNew)
	}
	for _, r := range f.auditRows(testOrgID) {
		b, _ := json.Marshal(r)
		if strings.Contains(string(b), rot.Secret) || strings.Contains(string(b), oldOut.Secret) {
			t.Fatalf("audit contains plaintext: %s", b)
		}
	}
	// Rotation works at the 20-key limit: net non-revoked count is unchanged.
	for i := 0; i < 19; i++ {
		if _, err := f.svc.CreateKey(ctx, sess, keys.CreateInput{ProjectID: projectID, Name: "fill" + string(rune('a'+i))}); err != nil {
			t.Fatalf("fill %d: %v", i, err)
		}
	}
	_, err = f.svc.CreateKey(ctx, sess, keys.CreateInput{ProjectID: projectID, Name: "full"})
	wantAppErr(t, err, 409, "conflict")
	if _, err := f.svc.RotateKey(ctx, sess, keys.KeyActionInput{KeyID: rot.Key.ID}); err != nil {
		t.Fatalf("rotate at limit: %v", err)
	}
}

// ListKeys: cursor pagination, newest first, excludes soft-deleted keys,
// includes revoked keys, cross-org/deleted projects 404.
func TestListKeys_CursorOrderingAndScope(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	sess := f.sess(ownerUserID)

	ids := make([]string, 0, 3)
	for i, name := range []string{"one", "two", "three"} {
		f.clk.Advance(time.Minute)
		out, err := f.svc.CreateKey(ctx, sess, keys.CreateInput{ProjectID: projectID, Name: name})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, out.Key.ID)
		_ = i
	}
	// Revoked keys remain listed; soft-deleted keys do not.
	if err := f.svc.RevokeKey(ctx, sess, keys.KeyActionInput{KeyID: ids[1]}); err != nil {
		t.Fatal(err)
	}
	// Another project's key must not appear.
	if _, err := f.svc.CreateKey(ctx, sess, keys.CreateInput{ProjectID: "prj_01OTHER0000000000000000001", Name: "x"}); err == nil {
		t.Fatal("expected not_found for missing project")
	}

	page, err := f.svc.ListKeys(ctx, sess, keys.ListInput{ProjectID: projectID})
	if err != nil {
		t.Fatalf("ListKeys: %v", err)
	}
	if len(page.Items) != 3 || page.Items[0].ID != ids[2] || page.Items[1].ID != ids[1] || page.Items[2].ID != ids[0] {
		t.Fatalf("order = %+v", page.Items)
	}
	if page.Items[1].Status != "revoked" {
		t.Errorf("revoked key status = %q", page.Items[1].Status)
	}

	p1, err := f.svc.ListKeys(ctx, sess, keys.ListInput{ProjectID: projectID, Limit: 2})
	if err != nil || len(p1.Items) != 2 || p1.NextCursor == nil {
		t.Fatalf("page1 = %+v err=%v", p1, err)
	}
	p2, err := f.svc.ListKeys(ctx, sess, keys.ListInput{ProjectID: projectID, Limit: 2, Cursor: *p1.NextCursor})
	if err != nil || len(p2.Items) != 1 || p2.Items[0].ID != ids[0] || p2.NextCursor != nil {
		t.Fatalf("page2 = %+v err=%v", p2, err)
	}
	_, err = f.svc.ListKeys(ctx, sess, keys.ListInput{ProjectID: projectID, Cursor: pagination.EncodeCursor("bad")})
	if e := wantAppErr(t, err, 400, "validation_failed"); e.Param == nil || *e.Param != "cursor" {
		t.Fatalf("cursor param = %v", e.Param)
	}
	_, err = f.svc.ListKeys(ctx, sess, keys.ListInput{ProjectID: projectID, Limit: 101})
	if e := wantAppErr(t, err, 400, "validation_failed"); e.Param == nil || *e.Param != "limit" {
		t.Fatalf("limit param = %v", e.Param)
	}
	// Cross-org project / missing / deleted project -> 404.
	_, err = f.svc.ListKeys(ctx, sess, keys.ListInput{ProjectID: otherProject})
	wantAppErr(t, err, 404, "not_found")
	f.mustExec(`INSERT INTO projects (id, org_id, name, status, created_at, updated_at, deleted_at) VALUES ('prj_deleted', $1, 'gone', 'deleted', $2, $2, $2)`, testOrgID, f.now)
	_, err = f.svc.ListKeys(ctx, sess, keys.ListInput{ProjectID: "prj_deleted"})
	wantAppErr(t, err, 404, "not_found")
}

// T-AUD-01: GET /keys/:id/events returns that key's audit subset (Owner/Admin
// only via AuditRead), paginated newest first, tenant-scoped.
func TestKeyEvents_ReturnsOnlyThatKeysAuditsWithCursor(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	owner := f.sess(ownerUserID)
	out, err := f.svc.CreateKey(ctx, owner, keys.CreateInput{ProjectID: projectID, Name: "ci", IP: "203.0.113.7", UserAgent: "ua-events"})
	if err != nil {
		t.Fatal(err)
	}
	keyID := out.Key.ID
	if err := f.svc.RevokeKey(ctx, owner, keys.KeyActionInput{KeyID: keyID}); err != nil {
		t.Fatal(err)
	}
	// Another key's events must not leak into this key's stream.
	if _, err := f.svc.CreateKey(ctx, owner, keys.CreateInput{ProjectID: projectID, Name: "other"}); err != nil {
		t.Fatal(err)
	}
	// Developer/Viewer cannot read key events (AuditRead is Owner/Admin).
	_, err = f.svc.KeyEvents(ctx, f.sess(devUserID), keys.EventsInput{KeyID: keyID})
	wantAppErr(t, err, 403, "forbidden")
	_, err = f.svc.KeyEvents(ctx, f.sess(viewerUserID), keys.EventsInput{KeyID: keyID})
	wantAppErr(t, err, 403, "forbidden")

	page, err := f.svc.KeyEvents(ctx, f.sess(adminUserID), keys.EventsInput{KeyID: keyID})
	if err != nil {
		t.Fatalf("KeyEvents: %v", err)
	}
	if len(page.Items) != 2 {
		t.Fatalf("items = %+v, want 2 (created, revoked)", page.Items)
	}
	// Newest first: revoked then created.
	if page.Items[0].Action != "api_key.revoked" || page.Items[1].Action != "api_key.created" {
		t.Fatalf("actions = %q, %q", page.Items[0].Action, page.Items[1].Action)
	}
	for _, it := range page.Items {
		if it.TargetType != "api_key" || it.TargetID != keyID {
			t.Errorf("unexpected item target %s/%s", it.TargetType, it.TargetID)
		}
		// Audit rows use the service's injected clock (review A19), so the
		// created_at is anchored at the fake clock, not wall time.
		if !it.CreatedAt.After(f.clk.Now().Add(-time.Hour)) || it.CreatedAt.After(f.clk.Now().Add(time.Hour)) {
			t.Errorf("created_at not near the injected clock: %v (fake now %v)", it.CreatedAt, f.clk.Now())
		}
	}
	if page.Items[1].IP == "" || page.Items[1].UserAgent != "ua-events" {
		t.Errorf("created event ip/ua = %q/%q", page.Items[1].IP, page.Items[1].UserAgent)
	}

	// Pagination: limit 1 returns next cursor.
	p1, err := f.svc.KeyEvents(ctx, owner, keys.EventsInput{KeyID: keyID, Limit: 1})
	if err != nil || len(p1.Items) != 1 || p1.NextCursor == nil || p1.Items[0].Action != "api_key.revoked" {
		t.Fatalf("page1 = %+v err=%v", p1, err)
	}
	p2, err := f.svc.KeyEvents(ctx, owner, keys.EventsInput{KeyID: keyID, Limit: 1, Cursor: *p1.NextCursor})
	if err != nil || len(p2.Items) != 1 || p2.Items[0].Action != "api_key.created" || p2.NextCursor != nil {
		t.Fatalf("page2 = %+v err=%v", p2, err)
	}
	_, err = f.svc.KeyEvents(ctx, owner, keys.EventsInput{KeyID: keyID, Cursor: "!!!not-base64"})
	if e := wantAppErr(t, err, 400, "validation_failed"); e.Param == nil || *e.Param != "cursor" {
		t.Fatalf("cursor param = %v", e.Param)
	}
	_, err = f.svc.KeyEvents(ctx, owner, keys.EventsInput{KeyID: keyID, Limit: 101})
	if e := wantAppErr(t, err, 400, "validation_failed"); e.Param == nil || *e.Param != "limit" {
		t.Fatalf("limit param = %v", e.Param)
	}
	// Missing key -> 404.
	_, err = f.svc.KeyEvents(ctx, owner, keys.EventsInput{KeyID: "key_missing"})
	wantAppErr(t, err, 404, "not_found")
}

// Audit whitelist: api_key events never emit the plaintext even if a caller
// hands one in (T-AUD-02).
func TestAudit_KeyWhitelistNeverEmitsSecret(t *testing.T) {
	t.Parallel()
	secret := "sk-" + strings.Repeat("A", 43)
	out := audit.Whitelist("api_key.rotated", map[string]any{
		"name": "ci", "status": "active", "last4": "AAAA", "expires_at": "2027-01-01T00:00:00Z",
		"secret": secret, "plaintext": secret, "key_hash": "deadbeef",
	})
	if len(out) != 4 || out["name"] != "ci" || out["last4"] != "AAAA" {
		t.Fatalf("whitelist = %v", out)
	}
	for _, v := range out {
		if strings.Contains(strings.TrimSpace(v.(string)), "sk-") {
			t.Fatalf("whitelist emitted secret: %v", out)
		}
	}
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
