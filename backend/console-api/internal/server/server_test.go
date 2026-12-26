package server_test

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/config"
	"github.com/poorCode/sass-platform/backend/console-api/internal/server"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/obslog"
	"github.com/poorCode/sass-platform/backend/internal/password"
	"github.com/poorCode/sass-platform/backend/internal/token"
	"github.com/zeromicro/go-zero/core/logx"
	"github.com/zeromicro/go-zero/core/proc"
	"github.com/zeromicro/go-zero/core/service"
	"github.com/zeromicro/go-zero/core/stores/redis"
	"github.com/zeromicro/go-zero/rest"
)

const siteOrigin = "http://localhost:3000"

type env struct {
	t      *testing.T
	base   string
	client *http.Client
	db     *sql.DB
	orgID  string
	email  string
	pw     string
	userID string
	invTok string
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	return port
}

func startServer(t *testing.T, opts ...func(*config.Config, *env)) (*env, string) {
	t.Helper()
	db, _ := dbtest.TempDB(t)
	rds := redis.MustNewRedis(redis.RedisConf{Host: dbtest.RedisAddr(), Type: "node"})

	suffix := strings.ToLower(ids.Real("e_"))
	e := &env{
		t:      t,
		orgID:  "org_01HTTPTESTORG0000000000001",
		email:  "owner-" + suffix + "@example.com",
		pw:     "correct-horse-battery",
		userID: "usr_01HTTPTESTUSER000000000001",
	}
	hash, err := password.Hash(e.pw)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO organizations (id, name, status) VALUES ($1, 'Acme', 'active')`, []any{e.orgID}},
		{`INSERT INTO users (user_id, email, password_hash, status) VALUES ($1, $2, $3, 'active')`, []any{e.userID, e.email, hash}},
		{`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ('mem_http_1', $1, $2, 'owner', 'active')`, []any{e.userID, e.orgID}},
	} {
		if _, err := db.Exec(q.sql, q.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	e.invTok = "invite-http-token-" + suffix
	if _, err := db.Exec(`INSERT INTO invitations (inv_id, org_id, email, role, token_hash, invited_by, status, expires_at)
		VALUES ('inv_http_1', $1, $2, 'developer', $3, 'system', 'pending', $4)`,
		e.orgID, "invitee-"+suffix+"@example.com", token.HashSecret(e.invTok), time.Now().UTC().Add(7*24*time.Hour)); err != nil {
		t.Fatalf("seed invitation: %v", err)
	}

	port := freePort(t)
	c := config.Config{
		RestConf: restConf(port),
		Redis:    redis.RedisConf{Host: dbtest.RedisAddr(), Type: "node"},
		Auth: config.AuthConf{
			SiteOrigin: siteOrigin, SessionSecret: "http-test-secret",
			CookieSecure: false, IdleTTL: 2 * time.Hour, AbsoluteTTL: 12 * time.Hour,
			LoginMaxFailures: 10, LoginWindow: 15 * time.Minute, ResetPasswordMaxPerIP: 10,
		},
	}
	c.DatabaseURL = dbtest.DatabaseURL()
	for _, opt := range opts {
		opt(&c, e)
	}
	e.db = db
	// Honour a Redis override from opts (e.g. closed port for /readyz tests).
	if c.Redis.Host != dbtest.RedisAddr() {
		rds = redis.MustNewRedis(c.Redis)
	}

	srv := server.New(c, db, rds)
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.Start()
	}()
	t.Cleanup(func() {
		proc.Shutdown()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
	})

	addr := fmt.Sprintf("127.0.0.1:%d", port)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond); err == nil {
			_ = conn.Close()
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	e.base = "http://" + addr
	e.client = &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return e, e.invTok
}

func restConf(port int) rest.RestConf {
	lc := logx.LogConf{Mode: "console", Level: "error"}
	obslog.ApplyLogConf(&lc, "console-api-test")
	return rest.RestConf{
		ServiceConf: service.ServiceConf{
			Name: "console-api-test",
			Log:  lc,
		},
		Host: "127.0.0.1",
		Port: port,
	}
}

func (e *env) do(method, path string, body any, cookies []*http.Cookie, headers map[string]string) *http.Response {
	e.t.Helper()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			e.t.Fatal(err)
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, e.base+path, rdr)
	if err != nil {
		e.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if _, ok := headers["Origin"]; !ok && method != http.MethodGet {
		req.Header.Set("Origin", siteOrigin)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		e.t.Fatalf("%s %s: %v", method, path, err)
	}
	return resp
}

func decodeJSON(t *testing.T, resp *http.Response, v any) {
	t.Helper()
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatalf("decode %s: %v", b, err)
	}
}

func errorCode(t *testing.T, resp *http.Response) string {
	t.Helper()
	var env struct {
		Error struct {
			Code      string `json:"code"`
			RequestID string `json:"request_id"`
		} `json:"error"`
	}
	decodeJSON(t, resp, &env)
	return env.Error.Code
}

// The HTTP tests below run serially (no t.Parallel): the go-zero server
// registry and proc shutdown listeners are process-global.

func TestHTTP_LoginCreatesSessionCookieAndSessionEndpoint(t *testing.T) {
	e, _ := startServer(t)

	// Wrong password: 401 invalid_credentials with envelope + request id.
	resp := e.do(http.MethodPost, "/console/api/auth/login", map[string]string{"email": e.email, "password": "wrong-password-123"}, nil, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong password status = %d", resp.StatusCode)
	}
	if code := errorCode(t, resp); code != "invalid_credentials" {
		t.Fatalf("code = %q", code)
	}
	if resp.Header.Get("x-request-id") == "" {
		t.Fatal("401 response missing x-request-id")
	}

	// Correct password: 200 + Set-Cookie with the __Host- attributes.
	resp = e.do(http.MethodPost, "/console/api/auth/login", map[string]string{"email": e.email, "password": e.pw}, nil, nil)
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("login status = %d %s", resp.StatusCode, b)
	}
	sc := resp.Header.Get("Set-Cookie")
	for _, attr := range []string{"__Host-session=", "Path=/", "HttpOnly", "SameSite=Lax"} {
		if !strings.Contains(sc, attr) {
			t.Errorf("Set-Cookie %q missing %q", sc, attr)
		}
	}
	var login struct {
		User         struct{ ID, Email, Status string } `json:"user"`
		Orgs         []map[string]string                `json:"orgs"`
		CurrentOrgID string                             `json:"current_org_id"`
		CSRFToken    string                             `json:"csrf_token"`
	}
	decodeJSON(t, resp, &login)
	if login.CurrentOrgID != e.orgID || login.CSRFToken == "" || len(login.Orgs) != 1 {
		t.Fatalf("login response = %+v", login)
	}
	cookies := resp.Cookies()

	// GET /session without the cookie: 401 unauthenticated.
	resp = e.do(http.MethodGet, "/console/api/session", nil, nil, nil)
	if resp.StatusCode != http.StatusUnauthorized || errorCode(t, resp) != "unauthenticated" {
		t.Fatalf("session without cookie status = %d", resp.StatusCode)
	}

	// GET /session with the cookie: current user, org, role, csrf, orgs.
	resp = e.do(http.MethodGet, "/console/api/session", nil, cookies, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("session status = %d", resp.StatusCode)
	}
	var sess struct {
		User struct {
			ID    string `json:"id"`
			Email string `json:"email"`
		} `json:"user"`
		CurrentOrg map[string]any `json:"current_org"`
		Role       string         `json:"role"`
		CSRFToken  string         `json:"csrf_token"`
		Orgs       []any          `json:"orgs"`
	}
	decodeJSON(t, resp, &sess)
	if sess.User.ID != e.userID || sess.CurrentOrg["id"] != e.orgID || sess.Role != "owner" || len(sess.Orgs) != 1 {
		t.Fatalf("session response = %+v", sess)
	}
	if sess.CSRFToken != login.CSRFToken {
		t.Fatalf("session csrf %q != login csrf %q", sess.CSRFToken, login.CSRFToken)
	}

	// POST /session/org without CSRF header: 403 csrf_failed.
	resp = e.do(http.MethodPost, "/console/api/session/org", map[string]string{"org_id": e.orgID}, cookies, nil)
	if resp.StatusCode != http.StatusForbidden || errorCode(t, resp) != "csrf_failed" {
		t.Fatalf("switch org without csrf status = %d", resp.StatusCode)
	}
	// With the CSRF header: 200 and the current org echoed.
	resp = e.do(http.MethodPost, "/console/api/session/org", map[string]string{"org_id": e.orgID}, cookies, map[string]string{"X-CSRF-Token": login.CSRFToken})
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("switch org status = %d %s", resp.StatusCode, b)
	}
	var sw struct {
		CurrentOrgID string `json:"current_org_id"`
		Role         string `json:"role"`
	}
	decodeJSON(t, resp, &sw)
	if sw.CurrentOrgID != e.orgID || sw.Role != "owner" {
		t.Fatalf("switch org response = %+v", sw)
	}

	// Logout clears the cookie and invalidates the session.
	resp = e.do(http.MethodPost, "/console/api/auth/logout", nil, cookies, map[string]string{"X-CSRF-Token": login.CSRFToken})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("logout status = %d", resp.StatusCode)
	}
	if sc := resp.Header.Get("Set-Cookie"); !strings.Contains(sc, "Max-Age=0") {
		t.Errorf("logout Set-Cookie = %q, want Max-Age=0", sc)
	}
	_ = resp.Body.Close()
	resp = e.do(http.MethodGet, "/console/api/session", nil, cookies, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("session after logout status = %d, want 401", resp.StatusCode)
	}
	_ = resp.Body.Close()
}

func TestHTTP_RequestIDAndSecurityHeadersAndJSONOnly(t *testing.T) {
	e, _ := startServer(t)

	// Malformed JSON: 400 invalid_request with envelope and x-request-id.
	r := e.do(http.MethodPost, "/console/api/auth/login", nil, nil, nil)
	_ = r.Body.Close()
	req, _ := http.NewRequest(http.MethodPost, e.base+"/console/api/auth/login", strings.NewReader("{not json"))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", siteOrigin)
	resp, err := e.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("malformed json status = %d", resp.StatusCode)
	}
	if code := errorCode(t, resp); code != "invalid_request" {
		t.Fatalf("malformed json code = %q", code)
	}
	if resp.Header.Get("X-Content-Type-Options") != "nosniff" || resp.Header.Get("Referrer-Policy") != "same-origin" {
		t.Errorf("security headers missing: %v", resp.Header)
	}
	if resp.Header.Get("x-request-id") == "" {
		t.Error("missing x-request-id")
	}

	// Non-JSON content type: 400 invalid_request.
	req, _ = http.NewRequest(http.MethodPost, e.base+"/console/api/auth/login", strings.NewReader("email=a"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", siteOrigin)
	resp, err = e.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("form content type status = %d", resp.StatusCode)
	}
	_ = resp.Body.Close()

	// Missing required field: 400 validation_failed with param.
	resp = e.do(http.MethodPost, "/console/api/auth/login", map[string]string{"email": e.email}, nil, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("missing password status = %d", resp.StatusCode)
	}
	var env struct {
		Error struct {
			Code  string  `json:"code"`
			Param *string `json:"param"`
		} `json:"error"`
	}
	decodeJSON(t, resp, &env)
	if env.Error.Code != "validation_failed" || env.Error.Param == nil || *env.Error.Param != "password" {
		t.Fatalf("missing password envelope = %+v", env)
	}
}

func TestHTTP_AcceptInviteNewAccountAndResetPassword(t *testing.T) {
	e, invTok := startServer(t)

	// Accept invite (new account): sets password, creates account, returns session cookie.
	r := e.do(http.MethodPost, "/console/api/auth/accept-invite", map[string]string{
		"token": invTok, "password": "brand-new-password-123",
	}, nil, nil)
	if r.StatusCode != http.StatusOK && r.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(r.Body)
		t.Fatalf("accept invite status = %d %s", r.StatusCode, b)
	}
	if sc := r.Header.Get("Set-Cookie"); !strings.Contains(sc, "__Host-session=") {
		t.Errorf("accept-invite Set-Cookie = %q", sc)
	}
	_ = r.Body.Close()

	// Invalid token: 409 invite_expired.
	r = e.do(http.MethodPost, "/console/api/auth/accept-invite", map[string]string{
		"token": "unknown-token", "password": "brand-new-password-123",
	}, nil, nil)
	if r.StatusCode != http.StatusConflict {
		t.Fatalf("bad invite token status = %d", r.StatusCode)
	}
	if code := errorCode(t, r); code != "invite_expired" {
		t.Fatalf("bad invite token code = %q", code)
	}

	// forgot-password is reserved/disabled: 404 not_found.
	r = e.do(http.MethodPost, "/console/api/auth/forgot-password", map[string]string{"email": e.email}, nil, nil)
	if r.StatusCode != http.StatusNotFound {
		t.Fatalf("forgot-password status = %d, want 404", r.StatusCode)
	}
	_ = r.Body.Close()
}

// T-AUTH-08 over HTTP: after the failure limit, login returns 429
// too_many_attempts with a Retry-After header on the wire (the go-zero error
// handler alone cannot set headers — the handler writes the envelope itself).
func TestHTTP_LoginFailureCounter429WithRetryAfterHeader(t *testing.T) {
	e, _ := startServer(t, func(c *config.Config, _ *env) {
		c.Auth.LoginMaxFailures = 2
	})
	ip := "198.51.100.77"

	for i := 0; i < 2; i++ {
		resp := e.do(http.MethodPost, "/console/api/auth/login", map[string]string{"email": e.email, "password": "wrong-password-123"}, nil, map[string]string{"X-Forwarded-For": ip})
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d, want 401", i, resp.StatusCode)
		}
		_ = resp.Body.Close()
	}
	resp := e.do(http.MethodPost, "/console/api/auth/login", map[string]string{"email": e.email, "password": e.pw}, nil, map[string]string{"X-Forwarded-For": ip})
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("3rd attempt status = %d, want 429", resp.StatusCode)
	}
	if got := resp.Header.Get("Retry-After"); got == "" || got == "0" {
		t.Fatalf("Retry-After = %q, want a positive number of seconds", got)
	}
	if code := errorCode(t, resp); code != "too_many_attempts" {
		t.Fatalf("code = %q, want too_many_attempts", code)
	}
}

// T-ISO-03: org_id is derived only from the session; a request-supplied
// org_id (query or body) never changes the acting org.
func TestHTTP_OrgIDDerivedOnlyFromSession(t *testing.T) {
	e, _ := startServer(t)
	otherOrg := "org_01HTTPTESTORG0000000000999"
	if _, err := e.db.Exec(`INSERT INTO organizations (id, name, status) VALUES ($1, 'Other', 'active')`, otherOrg); err != nil {
		t.Fatal(err)
	}

	resp := e.do(http.MethodPost, "/console/api/auth/login", map[string]string{
		"email": e.email, "password": e.pw, "org_id": otherOrg,
	}, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d", resp.StatusCode)
	}
	var login struct {
		CurrentOrgID string `json:"current_org_id"`
	}
	decodeJSON(t, resp, &login)
	// The body-supplied org_id is ignored.
	if login.CurrentOrgID != e.orgID {
		t.Fatalf("login current_org_id = %q, want session-derived %q", login.CurrentOrgID, e.orgID)
	}
	cookies := resp.Cookies()

	// GET /session?org_id=... still reports the session's org.
	resp = e.do(http.MethodGet, "/console/api/session?org_id="+otherOrg, nil, cookies, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("session status = %d", resp.StatusCode)
	}
	var sess struct {
		CurrentOrg struct {
			ID string `json:"id"`
		} `json:"current_org"`
	}
	decodeJSON(t, resp, &sess)
	if sess.CurrentOrg.ID != e.orgID {
		t.Fatalf("session current_org = %q, want session-derived %q", sess.CurrentOrg.ID, e.orgID)
	}
}

// Suspended org: login is rejected (T-OPS-07 / ops-console §4.2), and an
// existing session is limited to logout + GET /session with 403
// organization_suspended for everything else (console-api §7).
func TestHTTP_SuspendedOrg(t *testing.T) {
	e, _ := startServer(t)

	// Create a session first (org active).
	resp := e.do(http.MethodPost, "/console/api/auth/login", map[string]string{"email": e.email, "password": e.pw}, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d", resp.StatusCode)
	}
	var login struct {
		CSRFToken string `json:"csrf_token"`
	}
	decodeJSON(t, resp, &login)
	cookies := resp.Cookies()

	// Suspend the org. New logins are rejected with invalid_credentials.
	if _, err := e.db.Exec(`UPDATE organizations SET status = 'suspended' WHERE id = $1`, e.orgID); err != nil {
		t.Fatal(err)
	}
	resp = e.do(http.MethodPost, "/console/api/auth/login", map[string]string{"email": e.email, "password": e.pw}, nil, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("login on suspended org status = %d, want 401", resp.StatusCode)
	}
	if code := errorCode(t, resp); code != "invalid_credentials" {
		t.Fatalf("login on suspended org code = %q", code)
	}

	// Existing session: GET /session still works.
	resp = e.do(http.MethodGet, "/console/api/session", nil, cookies, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("session on suspended org status = %d, want 200", resp.StatusCode)
	}
	_ = resp.Body.Close()

	// Any other endpoint: 403 organization_suspended.
	resp = e.do(http.MethodPost, "/console/api/session/org", map[string]string{"org_id": e.orgID}, cookies, map[string]string{"X-CSRF-Token": login.CSRFToken})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("switch org on suspended org status = %d, want 403", resp.StatusCode)
	}
	if code := errorCode(t, resp); code != "organization_suspended" {
		t.Fatalf("status = %d", resp.StatusCode)
	}
}

// T-AUTH-05 golden 401 envelope: the runtime 401 body matches the golden
// fixture (with the dynamic request_id normalised).
func TestHTTP_Golden401EnvelopeMatchesFixture(t *testing.T) {
	e, _ := startServer(t)

	resp := e.do(http.MethodGet, "/console/api/session", nil, nil, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", resp.StatusCode)
	}
	var live map[string]any
	decodeJSON(t, resp, &live)

	golden, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "golden", "console", "error_envelope_401_unauthenticated.json"))
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	var want map[string]any
	if err := json.Unmarshal(golden, &want); err != nil {
		t.Fatal(err)
	}
	// Normalise volatile fields: request_id is per request.
	liveErr := live["error"].(map[string]any)
	wantErr := want["error"].(map[string]any)
	if liveErr["request_id"] == "" {
		t.Error("live request_id is empty")
	}
	for _, k := range []string{"message", "type", "param", "code"} {
		if liveErr[k] != wantErr[k] {
			t.Errorf("error.%s = %v, want golden %v", k, liveErr[k], wantErr[k])
		}
	}
	// The envelope carries the same key set as the golden fixture.
	if len(liveErr) != len(wantErr) {
		t.Errorf("error keys = %v, want same as golden %v", liveErr, wantErr)
	}
}

// Review A8: unknown routes and wrong methods return the platform error
// envelope with x-request-id (go-zero's 404/405 handlers run outside the
// middleware chain; server.go registers explicit ones).
func TestHTTP_NotFoundAndMethodNotAllowedEnvelopes(t *testing.T) {
	e, _ := startServer(t)
	// Unknown path -> 404 not_found envelope + x-request-id + JSON content type.
	resp := e.do(http.MethodGet, "/console/api/no-such-route", nil, nil, nil)
	body := readAll(t, resp)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (%s)", resp.StatusCode, body)
	}
	env := errorEnvelopeMap(t, body)
	if env["code"] != "not_found" || env["type"] != "not_found_error" {
		t.Fatalf("404 envelope = %v", env)
	}
	rid := resp.Header.Get("x-request-id")
	if rid == "" || env["request_id"] != rid {
		t.Fatalf("x-request-id = %q, error.request_id = %v", rid, env["request_id"])
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("404 Content-Type = %q", ct)
	}
	// Wrong method on an existing route -> 405 method_not_allowed envelope.
	resp = e.do(http.MethodGet, "/console/api/auth/login", nil, nil, nil)
	body = readAll(t, resp)
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405 (%s)", resp.StatusCode, body)
	}
	env = errorEnvelopeMap(t, body)
	if env["code"] != "method_not_allowed" || env["type"] != "invalid_request_error" {
		t.Fatalf("405 envelope = %v", env)
	}
	if rid := resp.Header.Get("x-request-id"); rid == "" || env["request_id"] != rid {
		t.Fatalf("405 x-request-id = %q, error.request_id = %v", rid, env["request_id"])
	}
}

func readAll(t *testing.T, resp *http.Response) []byte {
	t.Helper()
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func errorEnvelopeMap(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var env struct {
		Error map[string]any `json:"error"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("decode envelope %s: %v", body, err)
	}
	if env.Error == nil {
		t.Fatalf("missing error envelope: %s", body)
	}
	return env.Error
}

// Review A7: /readyz returns 503 service_unavailable when PG or Redis is
// unreachable and 200 {status:ready} when both are reachable.
func TestHTTP_ReadyzChecksDependencies(t *testing.T) {
	// Healthy: real PG + Redis.
	e, _ := startServer(t)
	resp := e.do(http.MethodGet, "/readyz", nil, nil, nil)
	body := readAll(t, resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"ready"`) {
		t.Fatalf("readyz healthy = %d %s", resp.StatusCode, body)
	}

	// Redis down: start a server whose Redis points at a closed port.
	e2, _ := startServer(t, func(c *config.Config, _ *env) {
		c.Redis = redis.RedisConf{Host: closedAddr(t), Type: "node", NonBlock: true, PingTimeout: 100 * time.Millisecond}
	})
	resp = e2.do(http.MethodGet, "/readyz", nil, nil, nil)
	body = readAll(t, resp)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("readyz with redis down = %d %s, want 503", resp.StatusCode, body)
	}
	if env := errorEnvelopeMap(t, body); env["code"] != "service_unavailable" {
		t.Fatalf("readyz redis down envelope = %v", env)
	}
	if resp.Header.Get("x-request-id") == "" {
		t.Error("x-request-id missing on 503 readyz")
	}
}

func closedAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	return addr
}
