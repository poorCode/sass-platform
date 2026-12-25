package auth_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
)

func TestSessionCookieFor_AndWriteHelpers(t *testing.T) {
	t.Parallel()
	st := &auth.SessionToken{Token: "tok", MaxAge: 43200}
	c := auth.SessionCookieFor(st, true)
	if c.Name != auth.SessionCookieName || c.Value != "tok" || c.MaxAge != 43200 || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.Path != "/" {
		t.Fatalf("SessionCookieFor = %+v", c)
	}
	rec := httptest.NewRecorder()
	auth.WriteSessionCookie(rec, st, true)
	if got := rec.Header().Get("Set-Cookie"); got == "" {
		t.Fatal("WriteSessionCookie did not set a cookie header")
	}
	rec = httptest.NewRecorder()
	auth.WriteClearSessionCookie(rec)
	if got := rec.Header().Get("Set-Cookie"); got == "" {
		t.Fatal("WriteClearSessionCookie did not set a cookie header")
	}
}

func TestCookieJar_MiddlewareAndWriteCookies(t *testing.T) {
	t.Parallel()
	var sawJar bool
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jar := auth.CookieJarFromContext(r.Context())
		jar.Add(&http.Cookie{Name: "a", Value: "b"})
		auth.WriteCookies(w, r)
		sawJar = true
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	auth.CookieJarMiddleware(next).ServeHTTP(rec, req)
	if !sawJar {
		t.Fatal("handler not called")
	}
	if got := rec.Header().Get("Set-Cookie"); got == "" {
		t.Fatal("WriteCookies did not write queued cookie")
	}
	// Without a jar in context, CookieJarFromContext returns a usable throwaway.
	jar := auth.CookieJarFromContext(context.Background())
	jar.Add(&http.Cookie{Name: "x", Value: "y"})
	rec = httptest.NewRecorder()
	jar.Write(rec)
	if rec.Header().Get("Set-Cookie") == "" {
		t.Fatal("throwaway jar Write did not write")
	}
}

func TestRawSessionCookie_ContextRoundTrip(t *testing.T) {
	t.Parallel()
	if got := auth.RawSessionCookieFromContext(context.Background()); got != "" {
		t.Fatalf("RawSessionCookieFromContext(empty) = %q", got)
	}
	ctx := auth.WithRawSessionCookie(context.Background(), "raw-token")
	if got := auth.RawSessionCookieFromContext(ctx); got != "raw-token" {
		t.Fatalf("RawSessionCookieFromContext = %q", got)
	}
}

func TestSessionContextAndScope(t *testing.T) {
	t.Parallel()
	if auth.SessionFromContext(context.Background()) != nil {
		t.Fatal("SessionFromContext(empty) != nil")
	}
	if auth.SessionFromContext(nil) != nil {
		t.Fatal("SessionFromContext(nil) != nil")
	}
	s := &auth.Session{CurrentOrgID: "org_x"}
	ctx := auth.WithSession(context.Background(), s)
	if got := auth.SessionFromContext(ctx); got != s {
		t.Fatalf("SessionFromContext = %p, want %p", got, s)
	}
	scope, err := s.Scope()
	if err != nil || scope.OrgID() != "org_x" {
		t.Fatalf("Scope = (%v, %v)", scope, err)
	}
}

func TestNewService_DefaultsApplyWhenZeroConfig(t *testing.T) {
	t.Parallel()
	svc := auth.NewService(nil, nil, nil, auth.Config{})
	cfg := svc.Config()
	if cfg.IdleTTL != 2*time.Hour || cfg.AbsoluteTTL != 12*time.Hour || cfg.LoginMaxFailures != 10 || cfg.LoginWindow != 15*time.Minute {
		t.Fatalf("defaults not applied: %+v", cfg)
	}
}
