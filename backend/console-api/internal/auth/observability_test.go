package auth_test

import (
	"context"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
)

// T-OBS-03 / §3.4: auth hooks feed the control-plane metrics: login
// success/failure counters and the session Redis fallback counter.
func TestAuthHooks_LoginSuccessFailureAndSessionFallback(t *testing.T) {
	t.Parallel()
	f := seedIdentity(t)
	var successes, failures, fallbacks int
	svc := auth.NewService(f.db, f.rds, f.clk, auth.Config{
		SessionSecret: testSecret, IdleTTL: 2 * time.Hour, AbsoluteTTL: 12 * time.Hour,
		LoginMaxFailures: 10, LoginWindow: 15 * time.Minute, ResetPasswordMaxPerIP: 10,
		LoginSuccessHook:    func() { successes++ },
		LoginFailureHook:    func() { failures++ },
		SessionFallbackHook: func() { fallbacks++ },
	})
	ctx := context.Background()
	// Failed login (wrong password) -> failure hook.
	if _, err := svc.Login(ctx, auth.LoginInput{Email: f.email, Password: "wrong-password-123", IP: "203.0.113.20"}); err == nil {
		t.Fatal("expected login failure")
	}
	if failures != 1 || successes != 0 {
		t.Fatalf("after failed login: successes=%d failures=%d", successes, failures)
	}
	// Successful login -> success hook.
	out, err := svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: "203.0.113.20"})
	if err != nil {
		t.Fatal(err)
	}
	if successes != 1 {
		t.Fatalf("successes = %d, want 1", successes)
	}
	// Warm session cache -> no fallback.
	if _, err := svc.Authenticate(ctx, out.Session.Token); err != nil {
		t.Fatal(err)
	}
	if fallbacks != 0 {
		t.Fatalf("fallbacks after warm cache = %d, want 0", fallbacks)
	}
	// Delete the Redis session snapshot -> PG fallback -> hook fires.
	if _, err := f.rds.DelCtx(ctx, "session:"+out.Session.TokenHash); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Authenticate(ctx, out.Session.Token); err != nil {
		t.Fatalf("Authenticate after cache drop: %v", err)
	}
	if fallbacks != 1 {
		t.Fatalf("fallbacks after cache miss = %d, want 1", fallbacks)
	}
}
