package auth_test

import (
	"context"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/ops-api/internal/auth"
)

// T-OBS-03 / §3.4: ops auth hooks feed login success/failure counters and the
// session Redis fallback counter.
func TestAuthHooks_LoginOutcomesAndSessionFallback(t *testing.T) {
	t.Parallel()
	f := seedOpsAdmin(t)
	var successes, failures, fallbacks int
	svc := auth.NewService(f.db, f.rds, f.clk, auth.Config{
		SessionSecret: testSecret, IdleTTL: 30 * time.Minute, AbsoluteTTL: 8 * time.Hour,
		LoginMaxFailures: 10, LoginWindow: 15 * time.Minute,
		LoginSuccessHook:    func() { successes++ },
		LoginFailureHook:    func() { failures++ },
		SessionFallbackHook: func() { fallbacks++ },
	})
	ctx := context.Background()
	if _, err := svc.Login(ctx, auth.LoginInput{Email: f.email, Password: "wrong-password-123", IP: "203.0.113.30"}); err == nil {
		t.Fatal("expected login failure")
	}
	if failures != 1 || successes != 0 {
		t.Fatalf("after failed login: successes=%d failures=%d", successes, failures)
	}
	out, err := svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: "203.0.113.30"})
	if err != nil {
		t.Fatal(err)
	}
	if successes != 1 {
		t.Fatalf("successes = %d, want 1", successes)
	}
	// Warm cache -> no fallback.
	if _, err := svc.Authenticate(ctx, out.Session.Token); err != nil {
		t.Fatal(err)
	}
	if fallbacks != 0 {
		t.Fatalf("fallbacks after warm cache = %d, want 0", fallbacks)
	}
	if _, err := f.rds.DelCtx(ctx, auth.SessionCachePrefix+out.Session.TokenHash); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Authenticate(ctx, out.Session.Token); err != nil {
		t.Fatalf("Authenticate after cache drop: %v", err)
	}
	if fallbacks != 1 {
		t.Fatalf("fallbacks after cache miss = %d, want 1", fallbacks)
	}
}
