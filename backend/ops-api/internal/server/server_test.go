package server_test

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/obslog"
	"github.com/poorCode/sass-platform/backend/internal/partition"
	"github.com/poorCode/sass-platform/backend/internal/password"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/config"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/server"
	"github.com/zeromicro/go-zero/core/logx"
	"github.com/zeromicro/go-zero/core/proc"
	"github.com/zeromicro/go-zero/core/service"
	"github.com/zeromicro/go-zero/core/stores/redis"
	"github.com/zeromicro/go-zero/rest"
)

const siteOrigin = "http://localhost:3000"

type env struct {
	t        *testing.T
	base     string
	client   *http.Client
	db       *sql.DB
	rds      *redis.Redis
	clk      *clock.Fake
	opuID    string
	email    string
	pw       string
	suffix   string
	tenantID string // a seeded tenant user
	orgID    string
	project  string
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

// startServer creates a temp DB (migrated), connects the shared Redis, seeds
// an ops admin and tenant fixtures and starts the ops-api server.
func startServer(t *testing.T, opts ...func(*config.Config, *env)) (*env, string) {
	t.Helper()
	db, _ := dbtest.TempDB(t)
	rds := redis.MustNewRedis(redis.RedisConf{Host: dbtest.RedisAddr(), Type: "node"})

	suffix := strings.ToLower(ids.Real("o_"))
	// The fake clock starts at the real current time (so audit rows land in
	// the provisioned monthly partitions) and tests advance it freely.
	now := time.Now().UTC().Truncate(time.Second)
	// Audit tables are monthly RANGE partitioned; ensure the current and the
	// next two months exist so tests advancing the clock by 30+ days can write.
	for i := 0; i < 3; i++ {
		for _, table := range []string{"audit_events", "ops_audit_events"} {
			if _, err := partition.EnsureMonth(t.Context(), db, table, now.AddDate(0, i, 0)); err != nil {
				t.Fatalf("ensure partition %s: %v", table, err)
			}
		}
	}
	e := &env{
		t:        t,
		db:       db,
		rds:      rds,
		clk:      clock.NewFake(now),
		opuID:    ids.Real("opu_"),
		email:    "ops-" + suffix + "@example.com",
		pw:       "correct-horse-battery",
		suffix:   suffix,
		tenantID: "usr_" + strings.ToUpper(strings.ReplaceAll(suffix, "_", "")) + "0",
		orgID:    "org_01OPSTESTORG" + strings.ToUpper(strings.ReplaceAll(suffix, "_", "")) + "0",
		project:  "prj_01OPSTESTPRJ" + strings.ToUpper(strings.ReplaceAll(suffix, "_", "")) + "0",
	}
	opsHash, err := password.Hash(e.pw)
	if err != nil {
		t.Fatal(err)
	}
	tenantHash, err := password.Hash("tenant-password-123")
	if err != nil {
		t.Fatal(err)
	}
	tenantEmail := "user-" + suffix + "@example.com"
	seed := []struct {
		q    string
		args []any
	}{
		{`INSERT INTO ops_users (ops_user_id, email, password_hash, status) VALUES ($1, $2, $3, 'active')`, []any{e.opuID, e.email, opsHash}},
		{`INSERT INTO organizations (id, name, status) VALUES ($1, 'Acme', 'active')`, []any{e.orgID}},
		{`INSERT INTO users (user_id, email, password_hash, status) VALUES ($1, $2, $3, 'active')`, []any{e.tenantID, tenantEmail, tenantHash}},
		{`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ($1, $2, $3, 'owner', 'active')`, []any{"mem_" + suffix, e.tenantID, e.orgID}},
		{`INSERT INTO projects (id, org_id, name, status) VALUES ($1, $2, 'default', 'active')`, []any{e.project, e.orgID}},
	}
	for _, s := range seed {
		if _, err := db.Exec(s.q, s.args...); err != nil {
			t.Fatalf("seed %q: %v", s.q, err)
		}
	}

	port := freePort(t)
	c := config.Config{
		RestConf:         restConf(port),
		DatabaseURL:      dbtest.DatabaseURL(),
		Redis:            redis.RedisConf{Host: dbtest.RedisAddr(), Type: "node"},
		ConsoleBaseURL:   "https://console.example.com",
		RetireNoticeDays: 30,
		Auth: config.AuthConf{
			SiteOrigin: siteOrigin, SessionSecret: "ops-http-test-secret",
			CookieSecure: false, IdleTTL: 30 * time.Minute, AbsoluteTTL: 8 * time.Hour,
			LoginMaxFailures: 10, LoginWindow: 15 * time.Minute,
		},
	}
	for _, opt := range opts {
		opt(&c, e)
	}
	// Honour a Redis override from opts (e.g. closed port for /readyz tests).
	if c.Redis.Host != dbtest.RedisAddr() {
		rds = redis.MustNewRedis(c.Redis)
		e.rds = rds
	}

	srv := server.NewWithClock(c, db, rds, e.clk)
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
	e.client = &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return e, tenantEmail
}

func restConf(port int) rest.RestConf {
	lc := logx.LogConf{Mode: "console", Level: "error"}
	obslog.ApplyLogConf(&lc, "ops-api-test")
	return rest.RestConf{
		ServiceConf: service.ServiceConf{
			Name: "ops-api-test",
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
	code, _ := errorFields(t, resp)
	return code
}

// errorFields reads the error envelope once and returns (code, param).
func errorFields(t *testing.T, resp *http.Response) (string, string) {
	t.Helper()
	var env struct {
		Error struct {
			Code  string  `json:"code"`
			Param *string `json:"param"`
		} `json:"error"`
	}
	decodeJSON(t, resp, &env)
	if env.Error.Param == nil {
		return env.Error.Code, ""
	}
	return env.Error.Code, *env.Error.Param
}

// login logs in as the seeded ops admin and returns (cookies, csrf).
func (e *env) login() ([]*http.Cookie, string) {
	e.t.Helper()
	resp := e.do(http.MethodPost, "/ops/api/auth/login", map[string]string{"email": e.email, "password": e.pw}, nil, nil)
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		e.t.Fatalf("login status = %d %s", resp.StatusCode, b)
	}
	var out struct {
		CSRFToken string `json:"csrf_token"`
	}
	decodeJSON(e.t, resp, &out)
	if out.CSRFToken == "" {
		e.t.Fatal("login returned empty csrf_token")
	}
	return resp.Cookies(), out.CSRFToken
}

// authed returns headers with the CSRF token for a write request.
func csrfHeaders(csrf string) map[string]string {
	return map[string]string{"X-CSRF-Token": csrf}
}

// createModel creates a model via the API and returns its decoded item.
func (e *env) createModel(cookies []*http.Cookie, csrf string, name string, extra map[string]any) map[string]any {
	e.t.Helper()
	body := map[string]any{
		"model_name": name, "provider": "openai", "router_model_id": "openai/" + name,
		"modalities": []string{"text"}, "context_window": 128000, "max_output_tokens": 4096,
	}
	for k, v := range extra {
		body[k] = v
	}
	resp := e.do(http.MethodPost, "/ops/api/models", body, cookies, csrfHeaders(csrf))
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		e.t.Fatalf("create model %q status = %d %s", name, resp.StatusCode, b)
	}
	var item map[string]any
	decodeJSON(e.t, resp, &item)
	return item
}

// The HTTP tests below run serially (no t.Parallel): the go-zero server
// registry and proc shutdown listeners are process-global.

func TestHTTP_LoginSessionLogoutAndCSRF(t *testing.T) {
	e, _ := startServer(t)

	// Wrong password: 401 invalid_credentials with envelope + request id.
	resp := e.do(http.MethodPost, "/ops/api/auth/login", map[string]string{"email": e.email, "password": "wrong-password-123"}, nil, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong password status = %d", resp.StatusCode)
	}
	if code := errorCode(t, resp); code != "invalid_credentials" {
		t.Fatalf("code = %q", code)
	}
	if resp.Header.Get("x-request-id") == "" {
		t.Fatal("401 missing x-request-id")
	}

	// Correct password: 200 + Set-Cookie with __Host-ops_session attributes.
	resp = e.do(http.MethodPost, "/ops/api/auth/login", map[string]string{"email": e.email, "password": e.pw}, nil, nil)
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("login status = %d %s", resp.StatusCode, b)
	}
	sc := resp.Header.Get("Set-Cookie")
	for _, attr := range []string{"__Host-ops_session=", "Path=/", "HttpOnly", "SameSite=Lax", "Max-Age=28800"} {
		if !strings.Contains(sc, attr) {
			t.Errorf("Set-Cookie %q missing %q", sc, attr)
		}
	}
	var login struct {
		User      struct{ ID, Email string } `json:"user"`
		CSRFToken string                     `json:"csrf_token"`
	}
	decodeJSON(t, resp, &login)
	if login.User.ID != e.opuID || login.User.Email != e.email || login.CSRFToken == "" {
		t.Fatalf("login response = %+v", login)
	}
	cookies := resp.Cookies()

	// GET /session without cookie: 401 unauthenticated (IMP-16 relies on this).
	resp = e.do(http.MethodGet, "/ops/api/session", nil, nil, nil)
	if resp.StatusCode != http.StatusUnauthorized || errorCode(t, resp) != "unauthenticated" {
		t.Fatalf("session without cookie status = %d", resp.StatusCode)
	}
	// GET /session with cookie: user + csrf.
	resp = e.do(http.MethodGet, "/ops/api/session", nil, cookies, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("session status = %d", resp.StatusCode)
	}
	var sess struct {
		User      struct{ ID, Email string } `json:"user"`
		CSRFToken string                     `json:"csrf_token"`
	}
	decodeJSON(t, resp, &sess)
	if sess.User.ID != e.opuID || sess.CSRFToken != login.CSRFToken {
		t.Fatalf("session response = %+v", sess)
	}

	// CSRF double check: write without X-CSRF-Token → 403 csrf_failed.
	resp = e.do(http.MethodGet, "/ops/api/models", nil, cookies, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list models status = %d", resp.StatusCode)
	}
	_ = resp.Body.Close()
	resp = e.do(http.MethodPost, "/ops/api/models", map[string]any{
		"model_name": "csrf-test", "provider": "p", "router_model_id": "r",
		"modalities": []string{"text"}, "context_window": 1, "max_output_tokens": 1,
	}, cookies, nil)
	if resp.StatusCode != http.StatusForbidden || errorCode(t, resp) != "csrf_failed" {
		t.Fatalf("write without csrf status = %d", resp.StatusCode)
	}
	// Wrong Origin with the right token → 403 csrf_failed.
	resp = e.do(http.MethodPost, "/ops/api/models", map[string]any{
		"model_name": "csrf-test", "provider": "p", "router_model_id": "r",
		"modalities": []string{"text"}, "context_window": 1, "max_output_tokens": 1,
	}, cookies, map[string]string{"X-CSRF-Token": login.CSRFToken, "Origin": "https://evil.example.com"})
	if resp.StatusCode != http.StatusForbidden || errorCode(t, resp) != "csrf_failed" {
		t.Fatalf("write with bad origin status = %d", resp.StatusCode)
	}

	// Logout clears the cookie and invalidates the session.
	resp = e.do(http.MethodPost, "/ops/api/auth/logout", nil, cookies, csrfHeaders(login.CSRFToken))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("logout status = %d", resp.StatusCode)
	}
	if sc := resp.Header.Get("Set-Cookie"); !strings.Contains(sc, "Max-Age=0") {
		t.Errorf("logout Set-Cookie = %q, want Max-Age=0", sc)
	}
	_ = resp.Body.Close()
	resp = e.do(http.MethodGet, "/ops/api/session", nil, cookies, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("session after logout status = %d, want 401", resp.StatusCode)
	}
	_ = resp.Body.Close()
}

func TestHTTP_RequestIDAndSecurityHeadersAndJSONOnly(t *testing.T) {
	e, _ := startServer(t)

	// Malformed JSON: 400 invalid_request with envelope, security headers, request id.
	req, _ := http.NewRequest(http.MethodPost, e.base+"/ops/api/auth/login", strings.NewReader("{not json"))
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
	if resp.Header.Get("X-Content-Type-Options") != "nosniff" || resp.Header.Get("Referrer-Policy") != "same-origin" ||
		resp.Header.Get("Content-Security-Policy") != "frame-ancestors 'none'" {
		t.Errorf("security headers missing: %v", resp.Header)
	}
	if resp.Header.Get("x-request-id") == "" {
		t.Error("missing x-request-id")
	}

	// Non-JSON content type: 400 invalid_request.
	req, _ = http.NewRequest(http.MethodPost, e.base+"/ops/api/auth/login", strings.NewReader("email=a"))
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
	resp = e.do(http.MethodPost, "/ops/api/auth/login", map[string]string{"email": e.email}, nil, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("missing password status=%d", resp.StatusCode)
	}
	if code, param := errorFields(t, resp); code != "validation_failed" || param != "password" {
		t.Fatalf("missing password code=%q param=%q", code, param)
	}

	// Ops cookie is not accepted by tenant-style login guards: a tenant
	// cookie name is not recognised here (T-OPS-01).
	resp = e.do(http.MethodGet, "/ops/api/session", nil, []*http.Cookie{{Name: "__Host-session", Value: "tenant-token"}}, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("tenant cookie accepted on ops-api: %d", resp.StatusCode)
	}
	_ = resp.Body.Close()
}

// T-OPS-01: the opu session cookie is not accepted by the tenant console and
// vice versa (HTTP level). This checks the ops side rejects tenant cookies and
// accepts only ops cookies; the console side isolation is covered by the
// shared isolation test in internal/auth.
func TestHTTP_OpsAuthIsolationTenantCookieRejected(t *testing.T) {
	e, _ := startServer(t)
	cookies, csrf := e.login()
	// Sanity: the ops cookie works.
	resp := e.do(http.MethodGet, "/ops/api/session", nil, cookies, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ops session status = %d", resp.StatusCode)
	}
	_ = resp.Body.Close()

	// A tenant session token (seeded in the tenant sessions table) is not
	// accepted by the ops API.
	tenantToken := "tenant-session-token-" + e.suffix
	if _, err := e.db.Exec(`INSERT INTO sessions (session_id, token_hash, user_id, current_org_id, idle_expires_at, absolute_expires_at)
		VALUES ($1, $2, $3, $4, $5, $6)`, "sess_"+e.suffix, sha256hex(tenantToken), e.tenantID, e.orgID,
		e.clk.Now().Add(time.Hour), e.clk.Now().Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	resp = e.do(http.MethodGet, "/ops/api/session", nil, []*http.Cookie{{Name: "__Host-session", Value: tenantToken}}, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("tenant session token accepted by ops-api: %d", resp.StatusCode)
	}
	_ = resp.Body.Close()
	// Even carrying the value under the ops cookie name is rejected (token
	// hashes are looked up in ops_sessions only).
	resp = e.do(http.MethodGet, "/ops/api/session", nil, []*http.Cookie{{Name: "__Host-ops_session", Value: tenantToken}}, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("tenant token under ops cookie accepted: %d", resp.StatusCode)
	}
	_ = resp.Body.Close()
	_ = csrf
}

// Review A8: unknown routes and wrong methods return the platform error
// envelope with x-request-id (go-zero's 404/405 handlers run outside the
// middleware chain; server.go registers explicit ones).
func TestHTTP_NotFoundAndMethodNotAllowedEnvelopes(t *testing.T) {
	e, _ := startServer(t)
	resp := e.do(http.MethodGet, "/ops/api/no-such-route", nil, nil, nil)
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (%s)", resp.StatusCode, body)
	}
	var env struct {
		Error struct {
			Type      string  `json:"type"`
			Code      string  `json:"code"`
			RequestID *string `json:"request_id"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("decode 404 envelope %s: %v", body, err)
	}
	if env.Error.Code != "not_found" || env.Error.Type != "not_found_error" {
		t.Fatalf("404 envelope = %s", body)
	}
	rid := resp.Header.Get("x-request-id")
	if rid == "" || env.Error.RequestID == nil || *env.Error.RequestID != rid {
		t.Fatalf("404 x-request-id = %q, error.request_id = %v", rid, env.Error.RequestID)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("404 Content-Type = %q", ct)
	}

	resp = e.do(http.MethodGet, "/ops/api/auth/login", nil, nil, nil)
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405 (%s)", resp.StatusCode, body)
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("decode 405 envelope %s: %v", body, err)
	}
	if env.Error.Code != "method_not_allowed" || env.Error.Type != "invalid_request_error" {
		t.Fatalf("405 envelope = %s", body)
	}
	if rid := resp.Header.Get("x-request-id"); rid == "" || env.Error.RequestID == nil || *env.Error.RequestID != rid {
		t.Fatalf("405 x-request-id = %q, error.request_id = %v", rid, env.Error.RequestID)
	}
}

// Review A7: /readyz returns 503 service_unavailable when PG or Redis is
// unreachable and 200 {status:ready} when both are reachable.
func TestHTTP_ReadyzChecksDependencies(t *testing.T) {
	// Healthy: real PG + Redis.
	e, _ := startServer(t)
	resp := e.do(http.MethodGet, "/readyz", nil, nil, nil)
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"ready"`) {
		t.Fatalf("readyz healthy = %d %s", resp.StatusCode, body)
	}

	// Redis down: server whose Redis points at a closed port.
	e2, _ := startServer(t, func(c *config.Config, _ *env) {
		c.Redis = redis.RedisConf{Host: closedAddr(t), Type: "node", NonBlock: true, PingTimeout: 100 * time.Millisecond}
	})
	resp = e2.do(http.MethodGet, "/readyz", nil, nil, nil)
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("readyz with redis down = %d %s, want 503", resp.StatusCode, body)
	}
	var env struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &env); err != nil || env.Error.Code != "service_unavailable" {
		t.Fatalf("readyz redis down body = %s (%v)", body, err)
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
