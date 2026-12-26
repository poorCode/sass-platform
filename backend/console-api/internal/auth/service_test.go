package auth_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/partition"
	"github.com/poorCode/sass-platform/backend/internal/password"
	"github.com/poorCode/sass-platform/backend/internal/token"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

const testSecret = "test-session-secret"

// newTestRedis connects to the shared test Redis. Tests isolate their keys by
// using a unique email/IP suffix per fixture (see seedIdentity).
func newTestRedis(t *testing.T) *redis.Redis {
	t.Helper()
	return redis.MustNewRedis(redis.RedisConf{Host: dbtest.RedisAddr(), Type: "node"})
}

type fixture struct {
	db    *sql.DB
	rds   *redis.Redis
	clk   *clock.Fake
	svc   *auth.Service
	orgID string
	org2  string
	user  string
	email string
	pw    string
	ip    string
}

func seedIdentity(t *testing.T) *fixture {
	t.Helper()
	db, _ := dbtest.TempDB(t)
	rds := newTestRedis(t)
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	seedAuditPartitions(t, db, now)
	suffix := strings.ToLower(ids.Real("t_")) // unique per test: isolates shared-Redis keys (emails are lowercase)
	f := &fixture{
		db:    db,
		rds:   rds,
		clk:   clock.NewFake(now),
		orgID: "org_01TESTORGNAME00000000000001",
		org2:  "org_01TESTORGNAME00000000000002",
		user:  "usr_01TESTUSERNAME000000000001",
		email: "owner-" + suffix + "@example.com",
		pw:    "correct-horse-battery",
		ip:    "10." + suffix + ".1", // unique per test: isolates IP-keyed redis rate limits
	}
	hash, err := password.Hash(f.pw)
	if err != nil {
		t.Fatal(err)
	}
	mustExec := func(q string, args ...any) {
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("seed %q: %v", q, err)
		}
	}
	mustExec(`INSERT INTO organizations (id, name, status) VALUES ($1, 'Acme', 'active'), ($2, 'Other', 'active')`, f.orgID, f.org2)
	mustExec(`INSERT INTO users (user_id, email, password_hash, status) VALUES ($1, $2, $3, 'active')`, f.user, f.email, hash)
	mustExec(`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ('mem_1', $1, $2, 'owner', 'active')`, f.user, f.orgID)
	mustExec(`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ('mem_2', $1, $2, 'viewer', 'active')`, f.user, f.org2)

	cfg := auth.Config{
		SessionSecret:         testSecret,
		IdleTTL:               2 * time.Hour,
		AbsoluteTTL:           12 * time.Hour,
		LoginMaxFailures:      10,
		LoginWindow:           15 * time.Minute,
		ResetPasswordMaxPerIP: 10,
	}
	f.svc = auth.NewService(db, rds, f.clk, cfg)
	return f
}

func TestLogin_SuccessCreatesSessionAndSetsLastLogin(t *testing.T) {
	t.Parallel()
	f := seedIdentity(t)
	ctx := context.Background()

	out, err := f.svc.Login(ctx, auth.LoginInput{
		Email: f.email, Password: f.pw, IP: "203.0.113.10", UserAgent: "test-agent",
	})
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	resp, sess := out, out.Session
	if resp.User.ID != f.user || resp.User.Email != f.email || resp.User.Status != "active" {
		t.Fatalf("resp.User = %+v", resp.User)
	}
	if resp.CurrentOrgID != f.orgID {
		t.Fatalf("CurrentOrgID = %q, want %q", resp.CurrentOrgID, f.orgID)
	}
	if len(resp.Orgs) != 2 {
		t.Fatalf("Orgs len = %d, want 2", len(resp.Orgs))
	}
	if resp.CSRFToken == "" || sess.Token == "" {
		t.Fatalf("csrf=%q token=%q", resp.CSRFToken, sess.Token)
	}
	if resp.CSRFToken != auth.DeriveCSRF(testSecret, sess.TokenHash) {
		t.Fatal("csrf token is not derived from the session token hash")
	}

	// Session row stores only the token hash.
	var hash, currentOrg string
	var idle, absolute time.Time
	if err := f.db.QueryRow(`SELECT token_hash, current_org_id, idle_expires_at, absolute_expires_at FROM sessions WHERE session_id = $1`, sess.SessionID).
		Scan(&hash, &currentOrg, &idle, &absolute); err != nil {
		t.Fatalf("query session: %v", err)
	}
	if hash == sess.Token || hash != sess.TokenHash {
		t.Fatalf("stored token_hash = %q, want hash %q (not the plaintext)", hash, sess.TokenHash)
	}
	if currentOrg != f.orgID {
		t.Fatalf("session current_org_id = %q", currentOrg)
	}
	if !idle.Equal(f.clk.Now().Add(2*time.Hour)) || !absolute.Equal(f.clk.Now().Add(12*time.Hour)) {
		t.Fatalf("expiry idle=%v abs=%v", idle, absolute)
	}

	// last_login_at is updated.
	var lastLogin sql.NullTime
	if err := f.db.QueryRow(`SELECT last_login_at FROM users WHERE user_id = $1`, f.user).Scan(&lastLogin); err != nil {
		t.Fatal(err)
	}
	if !lastLogin.Valid {
		t.Fatal("last_login_at not set after login")
	}

	// Audit: login.succeeded written (no before/after).
	var action string
	if err := f.db.QueryRow(`SELECT action FROM audit_events WHERE action = 'login.succeeded'`).Scan(&action); err != nil {
		t.Fatalf("login.succeeded audit missing: %v", err)
	}
}

func TestLogin_UniformInvalidCredentialsForUnknownEmailAndWrongPassword(t *testing.T) {
	t.Parallel()
	f := seedIdentity(t)
	ctx := context.Background()

	unknownEmail := "nobody-" + strings.ToLower(ids.Real("u_")) + "@example.com"
	for _, in := range []auth.LoginInput{
		{Email: unknownEmail, Password: "whatever-password", IP: "203.0.113.20"},
		{Email: f.email, Password: "wrong-password-123", IP: "203.0.113.20"},
	} {
		_, err := f.svc.Login(ctx, in)
		var appErr *apperror.Error
		if !errors.As(err, &appErr) || appErr.Status != 401 || appErr.Code != "invalid_credentials" {
			t.Fatalf("Login(%s) err = %v, want 401 invalid_credentials", in.Email, err)
		}
	}
}

func TestLogin_FailureCounter429TooManyAttemptsAndClearsOnSuccess(t *testing.T) {
	t.Parallel()
	f := seedIdentity(t)
	f.svc = f.svcWith(3, time.Minute)
	ctx := context.Background()
	ip := f.ip

	for i := 0; i < 3; i++ {
		_, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: "wrong-password-123", IP: ip})
		var appErr *apperror.Error
		if !errors.As(err, &appErr) || appErr.Code != "invalid_credentials" {
			t.Fatalf("attempt %d err = %v, want invalid_credentials", i, err)
		}
	}
	// 4th attempt within the window is rejected before checking credentials,
	// even with the correct password.
	_, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: ip})
	var appErr *apperror.Error
	if !errors.As(err, &appErr) || appErr.Status != 429 || appErr.Code != "too_many_attempts" {
		t.Fatalf("4th attempt err = %v, want 429 too_many_attempts", err)
	}
	if appErr.RetryAfter < 1 {
		t.Fatalf("RetryAfter = %d, want >= 1", appErr.RetryAfter)
	}
	// Counter is per (email, IP): another IP is unaffected.
	if _, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: f.ip + "1"}); err != nil {
		t.Fatalf("different IP blocked: %v", err)
	}
	// After the window passes the counter resets. Simulate the expiry by
	// deleting the counter key (the fixed-window TTL is set at first failure).
	key := "login:fail:" + f.email + ":" + ip
	if _, err := f.rds.DelCtx(ctx, key); err != nil {
		t.Fatalf("delete failure counter: %v", err)
	}
	if _, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: ip}); err != nil {
		t.Fatalf("after window: %v", err)
	}
}

func TestLogin_SuccessClearsFailureCounter(t *testing.T) {
	t.Parallel()
	f := seedIdentity(t)
	f.svc = f.svcWith(3, time.Minute)
	ctx := context.Background()
	ip := f.ip

	for i := 0; i < 2; i++ {
		_, _ = f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: "wrong-password-123", IP: ip})
	}
	// Successful login clears the counter...
	if _, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: ip}); err != nil {
		t.Fatalf("login: %v", err)
	}
	// ...so three fresh failures are allowed again before 429.
	for i := 0; i < 3; i++ {
		_, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: "wrong-password-123", IP: ip})
		var appErr *apperror.Error
		if !errors.As(err, &appErr) || appErr.Code != "invalid_credentials" {
			t.Fatalf("fresh failure %d err = %v, want invalid_credentials", i, err)
		}
	}
	if _, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: ip}); err == nil {
		t.Fatal("expected 429 after 3 fresh failures")
	}
}

func TestSession_ValidateSlidingIdleAndAbsoluteExpiry(t *testing.T) {
	t.Parallel()
	f := seedIdentity(t)
	ctx := context.Background()
	out, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: "203.0.113.10"})
	if err != nil {
		t.Fatal(err)
	}
	sess := out.Session

	// Valid right after login.
	if _, err := f.svc.Authenticate(ctx, sess.Token); err != nil {
		t.Fatalf("Authenticate fresh: %v", err)
	}

	// Advance 1h (< 2h idle): valid, idle expiry slides to now+2h.
	f.clk.Advance(time.Hour)
	got, err := f.svc.Authenticate(ctx, sess.Token)
	if err != nil {
		t.Fatalf("Authenticate after 1h: %v", err)
	}
	if got.Role != "owner" || got.Email != f.email || got.CSRFToken != auth.DeriveCSRF(testSecret, sess.TokenHash) {
		t.Fatalf("session = %+v", got)
	}
	var idle time.Time
	if err := f.db.QueryRow(`SELECT idle_expires_at FROM sessions WHERE session_id = $1`, sess.SessionID).Scan(&idle); err != nil {
		t.Fatal(err)
	}
	if !idle.Equal(f.clk.Now().Add(2 * time.Hour)) {
		t.Fatalf("idle_expires_at = %v, want %v", idle, f.clk.Now().Add(2*time.Hour))
	}

	// Idle timeout: no activity for 2h+ invalidates.
	f.clk.Advance(2*time.Hour + time.Minute)
	if _, err := f.svc.Authenticate(ctx, sess.Token); err == nil {
		t.Fatal("expected idle timeout")
	}
}

func TestSession_AbsoluteExpiryWinsEvenWithActivity(t *testing.T) {
	t.Parallel()
	f := seedIdentity(t)
	ctx := context.Background()
	out, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: "203.0.113.10"})
	if err != nil {
		t.Fatal(err)
	}
	sess := out.Session
	for i := 0; i < 7; i++ { // 7 * 1h45m = 12h15m, sliding idle never expires
		f.clk.Advance(105 * time.Minute)
		if i < 6 {
			if _, err := f.svc.Authenticate(ctx, sess.Token); err != nil {
				t.Fatalf("iteration %d: %v", i, err)
			}
		}
	}
	if _, err := f.svc.Authenticate(ctx, sess.Token); err == nil {
		t.Fatal("expected absolute expiry")
	}
}

func TestAuthenticate_RedisDownFallsBackToPG(t *testing.T) {
	t.Parallel()
	f := seedIdentity(t)
	ctx := context.Background()
	out, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: "203.0.113.10"})
	if err != nil {
		t.Fatal(err)
	}
	sess := out.Session
	// Point the Redis client at a closed port: validation must still succeed
	// from PG (T-AUTH-05).
	dead := redis.MustNewRedis(redis.RedisConf{Host: "127.0.0.1:1", Type: "node", NonBlock: true, PingTimeout: 100 * time.Millisecond})
	svc := auth.NewService(f.db, dead, f.clk, auth.Config{
		SessionSecret: testSecret, IdleTTL: 2 * time.Hour, AbsoluteTTL: 12 * time.Hour,
		LoginMaxFailures: 10, LoginWindow: 15 * time.Minute, ResetPasswordMaxPerIP: 10,
	})
	got, err := svc.Authenticate(ctx, sess.Token)
	if err != nil {
		t.Fatalf("Authenticate with Redis down: %v", err)
	}
	if got.UserID != f.user {
		t.Fatalf("user = %q", got.UserID)
	}
}

func TestRevoke_LogoutRevokesSessionImmediately(t *testing.T) {
	t.Parallel()
	f := seedIdentity(t)
	ctx := context.Background()
	out, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: "203.0.113.10"})
	if err != nil {
		t.Fatal(err)
	}
	sess := out.Session
	if err := f.svc.Logout(ctx, sess.Token, sessionFromToken(t, f, sess.Token)); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if _, err := f.svc.Authenticate(ctx, sess.Token); err == nil {
		t.Fatal("session valid after logout")
	}
}

func (f *fixture) svcWith(maxFailures int, window time.Duration) *auth.Service {
	return auth.NewService(f.db, f.rds, f.clk, auth.Config{
		SessionSecret: testSecret, IdleTTL: 2 * time.Hour, AbsoluteTTL: 12 * time.Hour,
		LoginMaxFailures: maxFailures, LoginWindow: window, ResetPasswordMaxPerIP: 10,
	})
}

func sessionFromToken(t *testing.T, f *fixture, token string) *auth.Session {
	t.Helper()
	s, err := f.svc.Authenticate(context.Background(), token)
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	return s
}

func TestRevokeAll_ChangePasswordRevokesAllSessions(t *testing.T) {
	t.Parallel()
	f := seedIdentity(t)
	ctx := context.Background()
	o1, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: "203.0.113.10"})
	if err != nil {
		t.Fatal(err)
	}
	o2, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: "203.0.113.11"})
	if err != nil {
		t.Fatal(err)
	}
	s1, s2 := o1.Session, o2.Session
	newSess, err := f.svc.ChangePassword(ctx, s1.Token, auth.ChangePasswordInput{
		CurrentPassword: f.pw, NewPassword: "brand-new-password-123",
		IP: "203.0.113.10", UserAgent: "ua",
	})
	if err != nil {
		t.Fatalf("ChangePassword: %v", err)
	}
	for _, tok := range []string{s1.Token, s2.Token} {
		if _, err := f.svc.Authenticate(ctx, tok); err == nil {
			t.Fatal("old session still valid after password change")
		}
	}
	// The current session is re-established (new token, same org).
	if newSess == nil || newSess.Token == "" || newSess.Token == s1.Token {
		t.Fatalf("re-login session = %+v", newSess)
	}
	if got, err := f.svc.Authenticate(ctx, newSess.Token); err != nil || got.CurrentOrgID != f.orgID {
		t.Fatalf("re-login session invalid: %v", err)
	}
	// New password works, old does not.
	if _, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: "203.0.113.10"}); err == nil {
		t.Fatal("old password still accepted")
	}
	if _, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: "brand-new-password-123", IP: "203.0.113.10"}); err != nil {
		t.Fatalf("new password login: %v", err)
	}
}

func TestChangePassword_WrongCurrentPasswordRejected(t *testing.T) {
	t.Parallel()
	f := seedIdentity(t)
	ctx := context.Background()
	o, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: "203.0.113.10"})
	if err != nil {
		t.Fatal(err)
	}
	s := o.Session
	_, err = f.svc.ChangePassword(ctx, s.Token, auth.ChangePasswordInput{
		CurrentPassword: "not-the-password", NewPassword: "brand-new-password-123",
	})
	if err == nil {
		t.Fatal("wrong current password accepted")
	}
	// Weak new password rejected by policy.
	_, err = f.svc.ChangePassword(ctx, s.Token, auth.ChangePasswordInput{
		CurrentPassword: f.pw, NewPassword: "short",
	})
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "12") {
		t.Fatalf("weak new password err = %v", err)
	}
}

func TestSwitchOrg_RequiresActiveMembershipAndReturnsRole(t *testing.T) {
	t.Parallel()
	f := seedIdentity(t)
	ctx := context.Background()
	o, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: "203.0.113.10"})
	if err != nil {
		t.Fatal(err)
	}
	s := o.Session
	sess, err := f.svc.Authenticate(ctx, s.Token)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := f.svc.SwitchOrg(ctx, sess, f.org2, "203.0.113.10", "ua")
	if err != nil {
		t.Fatalf("SwitchOrg: %v", err)
	}
	if resp.CurrentOrgID != f.org2 || resp.Role != "viewer" {
		t.Fatalf("resp = %+v", resp)
	}
	got, err := f.svc.Authenticate(ctx, s.Token)
	if err != nil {
		t.Fatal(err)
	}
	if got.CurrentOrgID != f.org2 || got.Role != "viewer" {
		t.Fatalf("session after switch = org %q role %q", got.CurrentOrgID, got.Role)
	}
	// Switching to an org without membership is not found.
	_, err = f.svc.SwitchOrg(ctx, sess, "org_does_not_exist", "203.0.113.10", "ua")
	var appErr *apperror.Error
	if !errors.As(err, &appErr) || appErr.Status != 404 || appErr.Code != "not_found" {
		t.Fatalf("switch to foreign org err = %v, want 404 not_found", err)
	}
	// switch audit written
	var n int
	if err := f.db.QueryRow(`SELECT count(*) FROM audit_events WHERE action = 'session.org_switched'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("session.org_switched audit count = %d, want 1", n)
	}
}

func TestSwitchOrg_RemovedMembershipNotAllowed(t *testing.T) {
	t.Parallel()
	f := seedIdentity(t)
	ctx := context.Background()
	o, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: "203.0.113.10"})
	if err != nil {
		t.Fatal(err)
	}
	s := o.Session
	sess, err := f.svc.Authenticate(ctx, s.Token)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(`UPDATE memberships SET status = 'removed' WHERE mem_id = 'mem_2'`); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.SwitchOrg(ctx, sess, f.org2, "203.0.113.10", "ua")
	if err == nil {
		t.Fatal("switched to org with removed membership")
	}
}

func TestResetPassword_ValidTokenSetsPasswordRevokesSessionsAndMarksUsed(t *testing.T) {
	t.Parallel()
	f := seedIdentity(t)
	ctx := context.Background()
	o, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: "203.0.113.10"})
	if err != nil {
		t.Fatal(err)
	}
	s := o.Session
	// Create a reset token as ops would (1h expiry, hash only).
	plain := "reset-token-value-1234567890"
	tokenHash := token.HashSecret(plain)
	if _, err := f.db.Exec(`INSERT INTO password_reset_tokens (token_id, user_id, token_hash, created_by, expires_at)
		VALUES ('prt_1', $1, $2, 'opu_1', $3)`, f.user, tokenHash, f.clk.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.ResetPassword(ctx, auth.ResetPasswordInput{
		Token: plain, NewPassword: "reset-new-password-123", IP: f.ip, UserAgent: "ua",
	}); err != nil {
		t.Fatalf("ResetPassword: %v", err)
	}
	// Sessions revoked.
	if _, err := f.svc.Authenticate(ctx, s.Token); err == nil {
		t.Fatal("session still valid after reset")
	}
	// Token marked used; second use fails with 400 invalid_request.
	var usedAt sql.NullTime
	if err := f.db.QueryRow(`SELECT used_at FROM password_reset_tokens WHERE token_id = 'prt_1'`).Scan(&usedAt); err != nil {
		t.Fatal(err)
	}
	if !usedAt.Valid {
		t.Fatal("reset token not marked used")
	}
	err = f.svc.ResetPassword(ctx, auth.ResetPasswordInput{Token: plain, NewPassword: "another-new-password-123", IP: f.ip})
	var appErr *apperror.Error
	if !errors.As(err, &appErr) || appErr.Status != 400 || appErr.Code != "invalid_request" {
		t.Fatalf("reuse err = %v, want 400 invalid_request", err)
	}
	// New password works.
	if _, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: "reset-new-password-123", IP: f.ip}); err != nil {
		t.Fatalf("login with reset password: %v", err)
	}
}

func TestResetPassword_InvalidExpiredUnknownTokenAll400(t *testing.T) {
	t.Parallel()
	f := seedIdentity(t)
	ctx := context.Background()

	// Unknown token.
	err := f.svc.ResetPassword(ctx, auth.ResetPasswordInput{Token: "unknown", NewPassword: "reset-new-password-123"})
	assertInvalidRequest(t, err)
	// Expired token.
	plain := "expired-token-value-1234567890"
	if _, err := f.db.Exec(`INSERT INTO password_reset_tokens (token_id, user_id, token_hash, created_by, expires_at)
		VALUES ('prt_2', $1, $2, 'opu_1', $3)`, f.user, token.HashSecret(plain), f.clk.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	err = f.svc.ResetPassword(ctx, auth.ResetPasswordInput{Token: plain, NewPassword: "reset-new-password-123"})
	assertInvalidRequest(t, err)
}

func TestResetPassword_WeakPasswordRejected(t *testing.T) {
	t.Parallel()
	f := seedIdentity(t)
	ctx := context.Background()
	plain := "reset-token-value-1234567890"
	if _, err := f.db.Exec(`INSERT INTO password_reset_tokens (token_id, user_id, token_hash, created_by, expires_at)
		VALUES ('prt_3', $1, $2, 'opu_1', $3)`, f.user, token.HashSecret(plain), f.clk.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	err := f.svc.ResetPassword(ctx, auth.ResetPasswordInput{Token: plain, NewPassword: "short"})
	var appErr *apperror.Error
	if !errors.As(err, &appErr) || appErr.Status != 400 || appErr.Code != "validation_failed" {
		t.Fatalf("weak reset password err = %v, want 400 validation_failed", err)
	}
}

func TestAuthenticate_DisabledUserAndSuspendedOrgAndRemovedMembership(t *testing.T) {
	t.Parallel()
	f := seedIdentity(t)
	ctx := context.Background()
	o, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: "203.0.113.10"})
	if err != nil {
		t.Fatal(err)
	}
	s := o.Session
	// Suspended org: session still authenticates, but org is suspended.
	if _, err := f.db.Exec(`UPDATE organizations SET status = 'suspended' WHERE id = $1`, f.orgID); err != nil {
		t.Fatal(err)
	}
	got, err := f.svc.Authenticate(ctx, s.Token)
	if err != nil {
		t.Fatalf("Authenticate on suspended org: %v", err)
	}
	if got.OrgStatus != "suspended" {
		t.Fatalf("OrgStatus = %q", got.OrgStatus)
	}
	if _, err := f.db.Exec(`UPDATE organizations SET status = 'active' WHERE id = $1`, f.orgID); err != nil {
		t.Fatal(err)
	}
	// Disabled user: immediate rejection.
	if _, err := f.db.Exec(`UPDATE users SET status = 'disabled' WHERE user_id = $1`, f.user); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Authenticate(ctx, s.Token); err == nil {
		t.Fatal("disabled user's session still accepted")
	}
	if _, err := f.db.Exec(`UPDATE users SET status = 'active' WHERE user_id = $1`, f.user); err != nil {
		t.Fatal(err)
	}
	// Current-org membership removed: the session is forced to another active
	// membership when one exists (console-identity §4) — the user has an active
	// membership in org2 (role viewer).
	if _, err := f.db.Exec(`UPDATE memberships SET status = 'removed' WHERE mem_id = 'mem_1'`); err != nil {
		t.Fatal(err)
	}
	got, err = f.svc.Authenticate(ctx, s.Token)
	if err != nil {
		t.Fatalf("forced switch to remaining org: %v", err)
	}
	if got.CurrentOrgID != f.org2 || got.Role != "viewer" {
		t.Fatalf("forced switch session = org %q role %q, want org2/viewer", got.CurrentOrgID, got.Role)
	}
	// With no active membership left, the session is invalidated.
	if _, err := f.db.Exec(`UPDATE memberships SET status = 'removed' WHERE mem_id = 'mem_2'`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Authenticate(ctx, s.Token); err == nil {
		t.Fatal("session accepted with no active membership")
	}
}

func TestLogin_DisabledUserIsInvalidCredentials(t *testing.T) {
	t.Parallel()
	f := seedIdentity(t)
	ctx := context.Background()
	if _, err := f.db.Exec(`UPDATE users SET status = 'disabled' WHERE user_id = $1`, f.user); err != nil {
		t.Fatal(err)
	}
	_, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: "203.0.113.10"})
	var appErr *apperror.Error
	if !errors.As(err, &appErr) || appErr.Status != 401 || appErr.Code != "invalid_credentials" {
		t.Fatalf("disabled login err = %v, want 401 invalid_credentials", err)
	}
}

func TestLogin_NoOrgsUserCannotLogin(t *testing.T) {
	t.Parallel()
	f := seedIdentity(t)
	ctx := context.Background()
	if _, err := f.db.Exec(`UPDATE memberships SET status = 'removed'`); err != nil {
		t.Fatal(err)
	}
	_, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: "203.0.113.10"})
	var appErr *apperror.Error
	if !errors.As(err, &appErr) || appErr.Status != 401 || appErr.Code != "invalid_credentials" {
		t.Fatalf("no-org login err = %v, want 401 invalid_credentials", err)
	}
}

func TestLogin_FailedAttemptWritesLoginFailedAudit(t *testing.T) {
	t.Parallel()
	f := seedIdentity(t)
	ctx := context.Background()
	_, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: "wrong-password-123", IP: "203.0.113.10", UserAgent: "ua"})
	if err == nil {
		t.Fatal("expected error")
	}
	var n int
	if err := f.db.QueryRow(`SELECT count(*) FROM audit_events WHERE action = 'login.failed'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("login.failed audit count = %d, want 1", n)
	}
}

func assertInvalidRequest(t *testing.T, err error) {
	t.Helper()
	var appErr *apperror.Error
	if !errors.As(err, &appErr) || appErr.Status != 400 || appErr.Code != "invalid_request" {
		t.Fatalf("err = %v, want 400 invalid_request", err)
	}
}

func seedInvitation(t *testing.T, f *fixture, email, role, status string, expires time.Time) string {
	t.Helper()
	plain := "invite-token-" + strings.ToLower(ids.Real("inv_"))
	if _, err := f.db.Exec(`INSERT INTO invitations (inv_id, org_id, email, role, token_hash, invited_by, status, expires_at)
		VALUES ($1, $2, $3, $4, $5, 'system', $6, $7)`,
		ids.Real("inv_"), f.org2, email, role, token.HashSecret(plain), status, expires); err != nil {
		t.Fatalf("seed invitation: %v", err)
	}
	return plain
}

func TestAcceptInvite_NewAccountCreatesUserMembershipAndSession(t *testing.T) {
	t.Parallel()
	f := seedIdentity(t)
	ctx := context.Background()
	email := "newbie-" + strings.ToLower(ids.Real("n")) + "@example.com"
	plain := seedInvitation(t, f, email, "developer", "pending", f.clk.Now().Add(7*24*time.Hour))

	out, err := f.svc.AcceptInvite(ctx, auth.AcceptInviteInput{
		Token: plain, Password: "brand-new-password-123", IP: f.ip, UserAgent: "ua",
	})
	if err != nil {
		t.Fatalf("AcceptInvite: %v", err)
	}
	if out.User.Email != email || out.CurrentOrgID != f.org2 || out.Session == nil {
		t.Fatalf("output = %+v", out)
	}
	// Session is valid and bound to the joined org.
	sess, err := f.svc.Authenticate(ctx, out.Session.Token)
	if err != nil {
		t.Fatalf("Authenticate new session: %v", err)
	}
	if sess.CurrentOrgID != f.org2 || sess.Role != "developer" || sess.Email != email {
		t.Fatalf("session = %+v", sess)
	}
	// Invitation marked accepted; membership exists.
	var invStatus string
	if err := f.db.QueryRow(`SELECT status FROM invitations WHERE email = $1`, email).Scan(&invStatus); err != nil || invStatus != "accepted" {
		t.Fatalf("invitation status = %q (err %v)", invStatus, err)
	}
	// Reusing the token fails with 409 invite_expired.
	_, err = f.svc.AcceptInvite(ctx, auth.AcceptInviteInput{Token: plain, Password: "brand-new-password-123"})
	var appErr *apperror.Error
	if !errors.As(err, &appErr) || appErr.Status != 409 || appErr.Code != "invite_expired" {
		t.Fatalf("reuse err = %v, want 409 invite_expired", err)
	}
}

func TestAcceptInvite_NewAccountRequiresValidPassword(t *testing.T) {
	t.Parallel()
	f := seedIdentity(t)
	ctx := context.Background()
	email := "newbie-" + strings.ToLower(ids.Real("n")) + "@example.com"
	plain := seedInvitation(t, f, email, "viewer", "pending", f.clk.Now().Add(7*24*time.Hour))

	if _, err := f.svc.AcceptInvite(ctx, auth.AcceptInviteInput{Token: plain}); err == nil {
		t.Fatal("accept without password succeeded")
	}
	_, err := f.svc.AcceptInvite(ctx, auth.AcceptInviteInput{Token: plain, Password: "short"})
	var appErr *apperror.Error
	if !errors.As(err, &appErr) || appErr.Status != 400 || appErr.Code != "validation_failed" {
		t.Fatalf("weak password err = %v, want 400 validation_failed", err)
	}
}

func TestAcceptInvite_ExistingAccountRequiresLoginAndSwitchesOrg(t *testing.T) {
	t.Parallel()
	f := seedIdentity(t)
	ctx := context.Background()
	plain := seedInvitation(t, f, f.email, "admin", "pending", f.clk.Now().Add(7*24*time.Hour))

	// Not logged in: 401 unauthenticated.
	_, err := f.svc.AcceptInvite(ctx, auth.AcceptInviteInput{Token: plain})
	var appErr *apperror.Error
	if !errors.As(err, &appErr) || appErr.Status != 401 {
		t.Fatalf("unauthenticated accept err = %v, want 401", err)
	}

	out, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: "203.0.113.10"})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := f.svc.Authenticate(ctx, out.Session.Token)
	if err != nil {
		t.Fatal(err)
	}
	acc, err := f.svc.AcceptInvite(ctx, auth.AcceptInviteInput{Token: plain, ExistingSession: sess})
	if err != nil {
		t.Fatalf("AcceptInvite existing: %v", err)
	}
	if acc.CurrentOrgID != f.org2 || acc.Session != nil {
		t.Fatalf("existing accept output = %+v", acc)
	}
	// Session now points at the joined org with the invited role.
	got, err := f.svc.Authenticate(ctx, out.Session.Token)
	if err != nil {
		t.Fatal(err)
	}
	if got.CurrentOrgID != f.org2 || got.Role != "admin" {
		t.Fatalf("session after accept = org %q role %q", got.CurrentOrgID, got.Role)
	}
}

func TestAcceptInvite_ExpiredOrRevokedTokenIs409(t *testing.T) {
	t.Parallel()
	f := seedIdentity(t)
	ctx := context.Background()
	for _, tc := range []struct {
		status string
		exp    time.Time
	}{
		{"pending", f.clk.Now().Add(-time.Minute)}, // expired
		{"revoked", f.clk.Now().Add(time.Hour)},    // revoked
	} {
		email := "x-" + strings.ToLower(ids.Real("n")) + "@example.com"
		plain := seedInvitation(t, f, email, "viewer", tc.status, tc.exp)
		_, err := f.svc.AcceptInvite(ctx, auth.AcceptInviteInput{Token: plain, Password: "brand-new-password-123"})
		var appErr *apperror.Error
		if !errors.As(err, &appErr) || appErr.Status != 409 || appErr.Code != "invite_expired" {
			t.Fatalf("%s invitation err = %v, want 409 invite_expired", tc.status, err)
		}
	}
	// Unknown token.
	_, err := f.svc.AcceptInvite(ctx, auth.AcceptInviteInput{Token: "unknown-token", Password: "brand-new-password-123"})
	var appErr *apperror.Error
	if !errors.As(err, &appErr) || appErr.Status != 409 || appErr.Code != "invite_expired" {
		t.Fatalf("unknown token err = %v, want 409 invite_expired", err)
	}
}

func TestSessionView_ReturnsUserOrgRoleCSRFAndOrgs(t *testing.T) {
	t.Parallel()
	f := seedIdentity(t)
	ctx := context.Background()
	out, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: "203.0.113.10"})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := f.svc.Authenticate(ctx, out.Session.Token)
	if err != nil {
		t.Fatal(err)
	}
	view, err := f.svc.SessionView(ctx, sess)
	if err != nil {
		t.Fatalf("SessionView: %v", err)
	}
	if view.User.ID != f.user || view.CurrentOrg.ID != f.orgID || view.Role != "owner" {
		t.Fatalf("view = %+v", view)
	}
	if view.CSRFToken == "" || view.CSRFToken != out.Session.CSRF {
		t.Fatalf("csrf = %q, want %q", view.CSRFToken, out.Session.CSRF)
	}
	if len(view.Orgs) != 2 {
		t.Fatalf("orgs = %d", len(view.Orgs))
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
