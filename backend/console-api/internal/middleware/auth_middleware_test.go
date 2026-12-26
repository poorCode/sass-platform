package middleware_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/middleware"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/httpmw"
	"github.com/poorCode/sass-platform/backend/internal/partition"
	"github.com/poorCode/sass-platform/backend/internal/password"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// seedSessionService creates a real auth.Service backed by a temp DB and
// returns the service plus a helper that seeds a valid session row+redis entry.
func seedSessionService(t *testing.T) (*auth.Service, *sql.DB, func(t *testing.T) string) {
	t.Helper()
	db, _ := dbtest.TempDB(t)
	rds := redis.MustNewRedis(redis.RedisConf{Host: dbtest.RedisAddr(), Type: "node"})
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	clk := clock.NewFake(now)
	// The audit writer follows the injected clock (review A19); provision the
	// audit partitions for the fake-clock month.
	for _, table := range []string{"audit_events", "ops_audit_events"} {
		if _, err := partition.EnsureMonth(context.Background(), db, table, now); err != nil {
			t.Fatal(err)
		}
	}
	svc := auth.NewService(db, rds, clk, auth.Config{SessionSecret: "test-secret"})

	hash, err := password.Hash("correct-horse-battery")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO organizations (id, name, status) VALUES ($1, 'Acme', 'active')`, testOrg); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO users (user_id, email, password_hash, status) VALUES ('usr_owner', 'owner@example.com', $1, 'active')`, hash); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ('mem_owner', 'usr_owner', $1, 'owner', 'active')`, testOrg); err != nil {
		t.Fatal(err)
	}
	seedToken := func(t *testing.T) string {
		t.Helper()
		out, err := svc.Login(t.Context(), auth.LoginInput{Email: "owner@example.com", Password: "correct-horse-battery", IP: "203.0.113.9"})
		if err != nil {
			t.Fatalf("login: %v", err)
		}
		return out.Session.Token
	}
	return svc, db, seedToken
}

func TestAuthMiddleware_RejectsMissingAndInvalidSession(t *testing.T) {
	t.Parallel()
	svc, _, _ := seedSessionService(t)
	mw := middleware.NewAuthMiddleware(svc)
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })

	rec := httptest.NewRecorder()
	mw.Handle(next).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/console/api/session", nil))
	if rec.Code != http.StatusUnauthorized || errorEnvelopeCode(t, rec) != "unauthenticated" {
		t.Fatalf("missing cookie status = %d body=%s", rec.Code, rec.Body.String())
	}

	req := httptest.NewRequest(http.MethodGet, "/console/api/session", nil)
	req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: "bogus-token"})
	rec = httptest.NewRecorder()
	mw.Handle(next).ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("invalid cookie status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestAuthMiddleware_StoresSessionAndRejectsSuspendedOrgExceptAllowed(t *testing.T) {
	t.Parallel()
	svc, db, seedToken := seedSessionService(t)
	mw := middleware.NewAuthMiddleware(svc)
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sess := auth.SessionFromContext(r.Context())
		if sess == nil || sess.UserID != "usr_owner" || sess.CurrentOrgID != testOrg || sess.Role != "owner" {
			t.Errorf("session in ctx = %+v", sess)
		}
		w.WriteHeader(http.StatusOK)
	})
	token := seedToken(t)

	req := func(method, path string) *http.Request {
		r := httptest.NewRequest(method, path, nil)
		r.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: token})
		return r
	}
	rec := httptest.NewRecorder()
	mw.Handle(next).ServeHTTP(rec, req(http.MethodGet, "/console/api/org"))
	if rec.Code != http.StatusOK {
		t.Fatalf("active org status = %d body=%s", rec.Code, rec.Body.String())
	}

	// Suspend the org: logout and GET /session remain allowed; everything else 403.
	if _, err := db.Exec(`UPDATE organizations SET status = 'suspended' WHERE id = $1`, testOrg); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{http.MethodGet, "/console/api/session", http.StatusOK},
		{http.MethodPost, "/console/api/auth/logout", http.StatusOK},
		{http.MethodGet, "/console/api/org", http.StatusForbidden},
		{http.MethodPost, "/console/api/members/leave", http.StatusForbidden},
	} {
		rec := httptest.NewRecorder()
		mw.Handle(next).ServeHTTP(rec, req(tc.method, tc.path))
		if rec.Code != tc.want {
			t.Errorf("%s %s on suspended org status = %d, want %d", tc.method, tc.path, rec.Code, tc.want)
		}
		if tc.want == http.StatusForbidden {
			var env struct {
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || env.Error.Code != "organization_suspended" {
				t.Errorf("%s %s code = %q (err %v)", tc.method, tc.path, env.Error.Code, err)
			}
		}
	}
}

func TestCSRFMiddleware_EnforcesTokenAndOriginOnWrites(t *testing.T) {
	t.Parallel()
	mw := httpmw.CSRFConfig{SiteOrigin: "https://console.example.com"}
	called := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true; w.WriteHeader(http.StatusOK) })

	newReq := func(method string, mutate func(*http.Request)) *http.Request {
		r := httptest.NewRequest(method, "/console/api/org", nil)
		r = r.WithContext(httpmw.WithCSRFToken(r.Context(), "tok"))
		if mutate != nil {
			mutate(r)
		}
		return r
	}

	// Read passes without CSRF.
	rec := httptest.NewRecorder()
	mw.Handler(next).ServeHTTP(rec, newReq(http.MethodGet, nil))
	if rec.Code != http.StatusOK || !called {
		t.Fatalf("GET status = %d called=%v", rec.Code, called)
	}

	called = false
	// Write missing header -> 403 csrf_failed.
	rec = httptest.NewRecorder()
	mw.Handler(next).ServeHTTP(rec, newReq(http.MethodPatch, func(r *http.Request) { r.Header.Set("Origin", "https://console.example.com") }))
	if rec.Code != http.StatusForbidden || called || errorEnvelopeCode(t, rec) != "csrf_failed" {
		t.Fatalf("missing csrf header status = %d called=%v body=%s", rec.Code, called, rec.Body.String())
	}

	// Write with header but wrong origin -> 403.
	rec = httptest.NewRecorder()
	mw.Handler(next).ServeHTTP(rec, newReq(http.MethodPatch, func(r *http.Request) {
		r.Header.Set("X-CSRF-Token", "tok")
		r.Header.Set("Origin", "https://evil.example.com")
	}))
	if rec.Code != http.StatusForbidden || called {
		t.Fatalf("bad origin status = %d called=%v", rec.Code, called)
	}

	// Write with header + matching origin -> 200.
	rec = httptest.NewRecorder()
	mw.Handler(next).ServeHTTP(rec, newReq(http.MethodPatch, func(r *http.Request) {
		r.Header.Set("X-CSRF-Token", "tok")
		r.Header.Set("Origin", "https://console.example.com")
	}))
	if rec.Code != http.StatusOK || !called {
		t.Fatalf("valid csrf status = %d called=%v body=%s", rec.Code, called, rec.Body.String())
	}
}
