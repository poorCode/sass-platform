package auth_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/poorCode/sass-platform/backend/ops-api/internal/auth"
)

func TestOpsSessionCookie_Attributes(t *testing.T) {
	t.Parallel()
	st := &auth.SessionToken{Token: "OPS_SESSION_TOKEN", MaxAge: 28800}
	c := auth.SessionCookieFor(st, true)
	if c.Name != "__Host-ops_session" || c.Value != "OPS_SESSION_TOKEN" || c.MaxAge != 28800 {
		t.Fatalf("cookie = %+v", c)
	}
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.Domain != "" {
		t.Fatalf("cookie attributes wrong: %+v", c)
	}
	// The ops cookie name is distinct from the tenant console cookie name so
	// both can co-exist without clobbering each other (ops-console §3.3).
	if auth.SessionCookieName != "__Host-ops_session" {
		t.Fatalf("SessionCookieName = %q", auth.SessionCookieName)
	}
	clr := auth.ClearSessionCookie(false)
	if clr.Name != "__Host-ops_session" || clr.MaxAge != -1 || clr.Secure || !clr.HttpOnly {
		t.Fatalf("ClearSessionCookie = %+v", clr)
	}
	if got := c.String(); !strings.Contains(got, "__Host-ops_session=OPS_SESSION_TOKEN; Path=/; Max-Age=28800; HttpOnly; Secure; SameSite=Lax") {
		t.Fatalf("Set-Cookie = %q", got)
	}
}

func TestDeriveCSRF_IsStableHMACOfTokenHash(t *testing.T) {
	t.Parallel()
	secret := "ops-session-secret"
	tokenHash := "abc123"
	got := auth.DeriveCSRF(secret, tokenHash)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(tokenHash))
	want := hex.EncodeToString(mac.Sum(nil))
	if got != want {
		t.Fatalf("DeriveCSRF = %q, want %q", got, want)
	}
	if auth.DeriveCSRF("other-secret", tokenHash) == got {
		t.Fatal("DeriveCSRF must depend on the secret")
	}
}

func TestCookieJar_MiddlewareAndWriteCookies(t *testing.T) {
	t.Parallel()
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth.CookieJarFromContext(r.Context()).Add(&http.Cookie{Name: "a", Value: "b"})
		auth.WriteCookies(w, r)
	})
	rec := httptest.NewRecorder()
	auth.CookieJarMiddleware(next).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Header().Get("Set-Cookie") == "" {
		t.Fatal("WriteCookies did not write queued cookie")
	}
	jar := auth.CookieJarFromContext(context.Background())
	jar.Add(&http.Cookie{Name: "x", Value: "y"})
	rec = httptest.NewRecorder()
	jar.Write(rec)
	if rec.Header().Get("Set-Cookie") == "" {
		t.Fatal("throwaway jar Write did not write")
	}
}

func TestSessionContextAndRawCookieRoundTrip(t *testing.T) {
	t.Parallel()
	if auth.SessionFromContext(context.Background()) != nil {
		t.Fatal("SessionFromContext(empty) != nil")
	}
	if auth.SessionFromContext(nil) != nil {
		t.Fatal("SessionFromContext(nil) != nil")
	}
	s := &auth.Session{OpsUserID: "opu_x", Email: "ops@example.com"}
	ctx := auth.WithSession(context.Background(), s)
	if auth.SessionFromContext(ctx) != s {
		t.Fatal("SessionFromContext did not return stored session")
	}
	if got := auth.RawSessionCookieFromContext(context.Background()); got != "" {
		t.Fatalf("RawSessionCookieFromContext(empty) = %q", got)
	}
	ctx = auth.WithRawSessionCookie(context.Background(), "raw")
	if got := auth.RawSessionCookieFromContext(ctx); got != "raw" {
		t.Fatalf("RawSessionCookieFromContext = %q", got)
	}
}

func TestNewService_DefaultsApplyWhenZeroConfig(t *testing.T) {
	t.Parallel()
	svc := auth.NewService(nil, nil, nil, auth.Config{})
	cfg := svc.Config()
	if cfg.IdleTTL != 30*60*1e9 || cfg.AbsoluteTTL != 8*3600*1e9 || cfg.LoginMaxFailures != 10 || cfg.LoginWindow != 15*60*1e9 {
		t.Fatalf("defaults not applied: %+v", cfg)
	}
}
