package auth_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/password"
	"github.com/poorCode/sass-platform/backend/internal/token"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/auth"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

func TestLogin_SuccessCreatesOpsSession(t *testing.T) {
	t.Parallel()
	f := seedOpsAdmin(t)
	ctx := context.Background()

	out, err := f.svc.Login(ctx, auth.LoginInput{
		Email: strings.ToUpper(f.email), Password: f.pw, IP: "203.0.113.10", UserAgent: "ops-agent",
	})
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	if out.User.ID != f.opuID || out.User.Email != f.email || out.CSRFToken == "" || out.Session == nil {
		t.Fatalf("output = %+v", out)
	}
	if out.Session.Token == "" || out.Session.MaxAge != 8*3600 {
		t.Fatalf("session token = %+v", out.Session)
	}
	if out.CSRFToken != auth.DeriveCSRF(testSecret, out.Session.TokenHash) {
		t.Fatal("csrf token is not derived from the session token hash")
	}

	// Only the SHA-256 hash is stored in ops_sessions (never the plaintext).
	var hash string
	var idle, abs time.Time
	if err := f.db.QueryRow(`SELECT token_hash, idle_expires_at, absolute_expires_at FROM ops_sessions WHERE session_id = $1`, out.Session.SessionID).
		Scan(&hash, &idle, &abs); err != nil {
		t.Fatalf("query ops_sessions: %v", err)
	}
	if hash != out.Session.TokenHash || hash == out.Session.Token {
		t.Fatalf("stored token_hash = %q, want hash of plaintext", hash)
	}
	if !idle.Equal(f.clk.Now().Add(30*time.Minute)) || !abs.Equal(f.clk.Now().Add(8*time.Hour)) {
		t.Fatalf("expiry idle=%v abs=%v", idle, abs)
	}

	// Redis hot-path snapshot is written under the ops_session: prefix.
	raw, err := f.rds.GetCtx(ctx, auth.SessionCachePrefix+out.Session.TokenHash)
	if err != nil || raw == "" {
		t.Fatalf("ops_session redis snapshot missing: %q %v", raw, err)
	}

	// last_login_at is updated.
	var lastLogin sql.NullTime
	if err := f.db.QueryRow(`SELECT last_login_at FROM ops_users WHERE ops_user_id = $1`, f.opuID).Scan(&lastLogin); err != nil {
		t.Fatal(err)
	}
	if !lastLogin.Valid {
		t.Fatal("last_login_at not set after login")
	}

	// login.succeeded is written to ops_audit_events (never the tenant table).
	var actor, target string
	if err := f.db.QueryRow(`SELECT actor, target_id FROM ops_audit_events WHERE action = 'login.succeeded'`).Scan(&actor, &target); err != nil {
		t.Fatalf("ops login.succeeded audit missing: %v", err)
	}
	if actor != f.opuID || target != f.opuID {
		t.Fatalf("audit actor=%q target=%q", actor, target)
	}
	if n := countRows(t, f.db, `SELECT count(*) FROM audit_events`); n != 0 {
		t.Fatalf("ops login wrote tenant audit_events (%d rows)", n)
	}
}

func TestLogin_UniformInvalidCredentials(t *testing.T) {
	t.Parallel()
	f := seedOpsAdmin(t)
	ctx := context.Background()

	unknown := "nobody-" + f.suffix + "@example.com"
	for _, in := range []auth.LoginInput{
		{Email: unknown, Password: "whatever-password-123", IP: "203.0.113.20"},
		{Email: f.email, Password: "wrong-password-123", IP: "203.0.113.20"},
	} {
		_, err := f.svc.Login(ctx, in)
		var appErr *apperror.Error
		if !errors.As(err, &appErr) || appErr.Status != 401 || appErr.Code != "invalid_credentials" {
			t.Fatalf("Login(%s) err = %v, want 401 invalid_credentials", in.Email, err)
		}
	}
}

func TestLogin_DisabledOpsUserIsInvalidCredentials(t *testing.T) {
	t.Parallel()
	f := seedOpsAdmin(t)
	ctx := context.Background()
	if _, err := f.db.Exec(`UPDATE ops_users SET status = 'disabled' WHERE ops_user_id = $1`, f.opuID); err != nil {
		t.Fatal(err)
	}
	_, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: f.ip})
	var appErr *apperror.Error
	if !errors.As(err, &appErr) || appErr.Status != 401 || appErr.Code != "invalid_credentials" {
		t.Fatalf("disabled login err = %v, want 401 invalid_credentials", err)
	}
}

// T-OPS-02: 15 min / 10 failures per (email, IP) → 429 too_many_attempts with
// Retry-After; success clears the counter.
func TestLogin_FailureCounter429AndClearsOnSuccess(t *testing.T) {
	t.Parallel()
	f := seedOpsAdmin(t)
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
	// 4th attempt is rejected before checking credentials, even with the right password.
	_, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: ip})
	var appErr *apperror.Error
	if !errors.As(err, &appErr) || appErr.Status != 429 || appErr.Code != "too_many_attempts" || appErr.RetryAfter < 1 {
		t.Fatalf("4th attempt err = %v, want 429 too_many_attempts with RetryAfter", err)
	}
	// Counter is per (email, IP): another IP is unaffected.
	if _, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: f.ip + "1"}); err != nil {
		t.Fatalf("different IP blocked: %v", err)
	}
	// Delete the failure counter to simulate the window expiring: success works
	// and clears the counter so fresh failures are allowed again.
	if _, err := f.rds.DelCtx(ctx, "ops_login:fail:"+f.email+":"+ip); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: ip}); err != nil {
		t.Fatalf("after window: %v", err)
	}
	for i := 0; i < 3; i++ {
		_, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: "wrong-password-123", IP: ip})
		var ae *apperror.Error
		if !errors.As(err, &ae) || ae.Code != "invalid_credentials" {
			t.Fatalf("fresh failure %d err = %v", i, err)
		}
	}
	if _, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: ip}); err == nil {
		t.Fatal("expected 429 after 3 fresh failures")
	}
}

// T-OPS-02: session idle 30 min / absolute 8 h with sliding renewal.
func TestSession_IdleAndAbsoluteExpiry(t *testing.T) {
	t.Parallel()
	f := seedOpsAdmin(t)
	ctx := context.Background()
	out, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: f.ip})
	if err != nil {
		t.Fatal(err)
	}
	tok := out.Session.Token
	if _, err := f.svc.Authenticate(ctx, tok); err != nil {
		t.Fatalf("Authenticate fresh: %v", err)
	}

	// 20m idle: still valid, idle expiry slides to now+30m.
	f.clk.Advance(20 * time.Minute)
	got, err := f.svc.Authenticate(ctx, tok)
	if err != nil {
		t.Fatalf("Authenticate after 20m: %v", err)
	}
	if got.OpsUserID != f.opuID || got.Email != f.email || got.CSRFToken != auth.DeriveCSRF(testSecret, out.Session.TokenHash) {
		t.Fatalf("session = %+v", got)
	}
	var idle time.Time
	if err := f.db.QueryRow(`SELECT idle_expires_at FROM ops_sessions WHERE session_id = $1`, out.Session.SessionID).Scan(&idle); err != nil {
		t.Fatal(err)
	}
	if !idle.Equal(f.clk.Now().Add(30 * time.Minute)) {
		t.Fatalf("idle_expires_at = %v, want %v", idle, f.clk.Now().Add(30*time.Minute))
	}

	// 31m idle → 401; also drop the Redis snapshot is fine (PG authoritative).
	f.clk.Advance(31 * time.Minute)
	if _, err := f.svc.Authenticate(ctx, tok); err == nil {
		t.Fatal("expected idle timeout")
	}

	// Absolute 8h wins even with constant activity.
	out2, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: f.ip})
	if err != nil {
		t.Fatal(err)
	}
	tok2 := out2.Session.Token
	for i := 0; i < 17; i++ { // 17 * 28m = 7h56m, sliding idle never expires
		f.clk.Advance(28 * time.Minute)
		if _, err := f.svc.Authenticate(ctx, tok2); err != nil {
			t.Fatalf("iteration %d: %v", i, err)
		}
	}
	f.clk.Advance(5 * time.Minute) // > 8h absolute
	if _, err := f.svc.Authenticate(ctx, tok2); err == nil {
		t.Fatal("expected absolute expiry")
	}
}

func TestAuthenticate_RedisDownFallsBackToPG(t *testing.T) {
	t.Parallel()
	f := seedOpsAdmin(t)
	ctx := context.Background()
	out, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: f.ip})
	if err != nil {
		t.Fatal(err)
	}
	dead := redis.MustNewRedis(redis.RedisConf{Host: "127.0.0.1:1", Type: "node", NonBlock: true, PingTimeout: 100 * time.Millisecond})
	svc := auth.NewService(f.db, dead, f.clk, auth.Config{
		SessionSecret: testSecret, IdleTTL: 30 * time.Minute, AbsoluteTTL: 8 * time.Hour,
		LoginMaxFailures: 10, LoginWindow: 15 * time.Minute,
	})
	got, err := svc.Authenticate(ctx, out.Session.Token)
	if err != nil {
		t.Fatalf("Authenticate with Redis down: %v", err)
	}
	if got.OpsUserID != f.opuID {
		t.Fatalf("user = %q", got.OpsUserID)
	}
}

// T-OPS-02: logout and disable revoke immediately.
func TestRevoke_LogoutAndDisableAreImmediate(t *testing.T) {
	t.Parallel()
	f := seedOpsAdmin(t)
	ctx := context.Background()
	o1, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: f.ip})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := f.svc.Authenticate(ctx, o1.Session.Token)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Logout(ctx, o1.Session.Token, sess); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if _, err := f.svc.Authenticate(ctx, o1.Session.Token); err == nil {
		t.Fatal("session valid after logout")
	}
	// logout is audited in ops_audit_events.
	if n := countRows(t, f.db, `SELECT count(*) FROM ops_audit_events WHERE action = 'logout'`); n != 1 {
		t.Fatalf("logout audit count = %d, want 1", n)
	}

	// Disable the ops user: an existing session is rejected immediately.
	o2, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: f.ip})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(`UPDATE ops_users SET status = 'disabled' WHERE ops_user_id = $1`, f.opuID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Authenticate(ctx, o2.Session.Token); err == nil {
		t.Fatal("disabled ops user's session still accepted")
	}
	// Re-enabling does not resurrect the revoked session once the cache is dropped.
	if _, err := f.db.Exec(`UPDATE ops_users SET status = 'active' WHERE ops_user_id = $1`, f.opuID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Authenticate(ctx, o2.Session.Token); err == nil {
		t.Fatal("session accepted after disable/enable without re-login")
	}
}

// T-OPS-02/T-OPS-01: revoking all sessions for an ops user (used by
// opsctl reset-password) invalidates the Redis snapshot and PG row.
func TestRevokeAllSessions_DropsPGAndRedis(t *testing.T) {
	t.Parallel()
	f := seedOpsAdmin(t)
	ctx := context.Background()
	o1, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: f.ip})
	if err != nil {
		t.Fatal(err)
	}
	o2, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: f.ip + "2"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.RevokeAllSessions(ctx, f.opuID); err != nil {
		t.Fatalf("RevokeAllSessions: %v", err)
	}
	for _, tok := range []string{o1.Session.Token, o2.Session.Token} {
		if _, err := f.svc.Authenticate(ctx, tok); err == nil {
			t.Fatal("session still valid after RevokeAllSessions")
		}
	}
}

// T-OPS-01: ops sessions and tenant sessions are completely isolated: an ops
// session token is not recognised by the tenant auth service and vice versa
// (distinct tables + distinct Redis prefixes + distinct cookie names).
func TestIsolation_OpsAndTenantSessionsDoNotCross(t *testing.T) {
	t.Parallel()
	f := seedOpsAdmin(t)
	ctx := context.Background()
	out, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: f.ip})
	if err != nil {
		t.Fatal(err)
	}
	opsTok := out.Session.Token

	// The tenant sessions table has no row for the ops token hash, and the
	// tenant Redis prefix (session:<hash>) has no key.
	var n int
	if err := f.db.QueryRow(`SELECT count(*) FROM sessions WHERE token_hash = $1`, out.Session.TokenHash).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("ops session leaked into tenant sessions table")
	}
	if raw, err := f.rds.GetCtx(ctx, "session:"+out.Session.TokenHash); err == nil && raw != "" {
		t.Fatalf("ops session cached under tenant prefix: %q", raw)
	}

	// A tenant session token is not valid for the ops auth service.
	hash, err := password.Hash("tenant-password-123")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(`INSERT INTO organizations (id, name, status) VALUES ('org_iso', 'Acme', 'active')`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(`INSERT INTO users (user_id, email, password_hash, status) VALUES ('usr_iso', $1, $2, 'active')`, "tenant-"+f.suffix+"@example.com", hash); err != nil {
		t.Fatal(err)
	}
	tenantPlain := "tenant-session-token-" + f.suffix
	if _, err := f.db.Exec(`INSERT INTO sessions (session_id, token_hash, user_id, current_org_id, idle_expires_at, absolute_expires_at)
		VALUES ('sess_iso', $1, 'usr_iso', 'org_iso', $2, $3)`, token.HashSecret(tenantPlain), f.clk.Now().Add(time.Hour), f.clk.Now().Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Authenticate(ctx, tenantPlain); err == nil {
		t.Fatal("ops auth accepted a tenant session token")
	}
	if _, err := f.svc.Authenticate(ctx, opsTok+"x"); err == nil {
		t.Fatal("tampered ops token accepted")
	}
}

func countRows(t *testing.T, db *sql.DB, q string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatalf("count %q: %v", q, err)
	}
	return n
}

// Logout with a nil session (already-expired request context) still revokes
// the session token and does not audit.
func TestLogout_NilSessionRevokesWithoutAudit(t *testing.T) {
	t.Parallel()
	f := seedOpsAdmin(t)
	ctx := context.Background()
	out, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: f.ip})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Logout(ctx, out.Session.Token, nil); err != nil {
		t.Fatalf("Logout(nil sess): %v", err)
	}
	if _, err := f.svc.Authenticate(ctx, out.Session.Token); err == nil {
		t.Fatal("session valid after logout with nil session")
	}
	if n := countRows(t, f.db, `SELECT count(*) FROM ops_audit_events WHERE action = 'logout'`); n != 0 {
		t.Fatalf("logout nil-session audit count = %d, want 0", n)
	}
}

// Empty token → 401; unknown token → 401; the negative cache returns 401 on
// repeated lookups and the PG fallback works when Redis is empty.
func TestAuthenticate_EmptyUnknownAndNegativeCache(t *testing.T) {
	t.Parallel()
	f := seedOpsAdmin(t)
	ctx := context.Background()
	if _, err := f.svc.Authenticate(ctx, ""); err == nil {
		t.Fatal("empty token accepted")
	}
	if _, err := f.svc.Authenticate(ctx, "unknown-token-"+f.suffix); err == nil {
		t.Fatal("unknown token accepted")
	}
	// Clear the negative-cache snapshot so the next call exercises the PG
	// miss path again.
	if _, err := f.rds.DelCtx(ctx, auth.SessionCachePrefix+token.HashSecret("unknown-token-"+f.suffix)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Authenticate(ctx, "unknown-token-"+f.suffix); err == nil {
		t.Fatal("unknown token accepted on PG fallback")
	}
}

// RevokeAllSessions with a nil Redis client must still revoke in PG.
func TestRevokeAllSessions_NoRedis(t *testing.T) {
	t.Parallel()
	f := seedOpsAdmin(t)
	ctx := context.Background()
	o, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: f.ip})
	if err != nil {
		t.Fatal(err)
	}
	svc := auth.NewService(f.db, nil, f.clk, auth.Config{SessionSecret: testSecret})
	if err := svc.RevokeAllSessions(ctx, f.opuID); err != nil {
		t.Fatalf("RevokeAllSessions no redis: %v", err)
	}
	if _, err := f.svc.Authenticate(ctx, o.Session.Token); err == nil {
		t.Fatal("session valid after RevokeAllSessions without redis")
	}
	// Service without Redis: login works (no snapshot) and validates via PG.
	svc2 := auth.NewService(f.db, nil, f.clk, auth.Config{SessionSecret: testSecret})
	o2, err := svc2.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: f.ip})
	if err != nil {
		t.Fatalf("Login without redis: %v", err)
	}
	if _, err := svc2.Authenticate(ctx, o2.Session.Token); err != nil {
		t.Fatalf("Authenticate without redis: %v", err)
	}
	// Failure counter with nil Redis: failures still return uniform 401.
	if _, err := svc2.Login(ctx, auth.LoginInput{Email: f.email, Password: "wrong-password-123", IP: f.ip}); err == nil {
		t.Fatal("wrong password accepted")
	}
	// Logout without Redis still revokes in PG.
	sess, err := svc2.Authenticate(ctx, o2.Session.Token)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc2.Logout(ctx, o2.Session.Token, sess); err != nil {
		t.Fatalf("Logout without redis: %v", err)
	}
	if _, err := svc2.Authenticate(ctx, o2.Session.Token); err == nil {
		t.Fatal("session valid after logout without redis")
	}
}

// Config defaults: zero fields get the ops defaults; explicit fields survive.
func TestNewService_ExplicitConfigPreserved(t *testing.T) {
	t.Parallel()
	svc := auth.NewService(nil, nil, nil, auth.Config{
		SessionSecret: "s", IdleTTL: 10 * time.Minute, AbsoluteTTL: time.Hour, LoginMaxFailures: 3, LoginWindow: time.Minute,
	})
	cfg := svc.Config()
	if cfg.IdleTTL != 10*time.Minute || cfg.AbsoluteTTL != time.Hour || cfg.LoginMaxFailures != 3 || cfg.LoginWindow != time.Minute {
		t.Fatalf("explicit config changed: %+v", cfg)
	}
}
