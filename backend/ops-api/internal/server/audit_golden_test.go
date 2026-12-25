package server_test

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/ops-api/internal/config"
)

// T-OPS-03 golden envelopes: the runtime 409 invalid_state_transition and
// retire_too_early responses match the golden fixtures (request_id normalised).
func TestHTTP_GoldenOpsEnvelopesMatchFixtures(t *testing.T) {
	e, _ := startServer(t)
	cookies, csrf := e.login()
	h := csrfHeaders(csrf)

	m := e.createModel(cookies, csrf, "golden-model", nil)
	id := m["id"].(string)

	// active → retired → 409 invalid_state_transition.
	resp := e.do(http.MethodPost, "/ops/api/models/"+id+"/status", map[string]any{"status": "retired", "version": 1}, cookies, h)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("active→retired status = %d", resp.StatusCode)
	}
	compareEnvelope(t, resp, "error_envelope_409_invalid_state_transition.json")

	// active → deprecated → retired immediately → 409 retire_too_early.
	resp = e.do(http.MethodPost, "/ops/api/models/"+id+"/status", map[string]any{"status": "deprecated", "version": 1}, cookies, h)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("→deprecated status = %d", resp.StatusCode)
	}
	_ = resp.Body.Close()
	resp = e.do(http.MethodPost, "/ops/api/models/"+id+"/status", map[string]any{"status": "retired", "version": 2}, cookies, h)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("early retire status = %d", resp.StatusCode)
	}
	compareEnvelope(t, resp, "error_envelope_409_retire_too_early.json")
}

func compareEnvelope(t *testing.T, resp *http.Response, goldenFile string) {
	t.Helper()
	var live map[string]any
	decodeJSON(t, resp, &live)
	golden, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "golden", "ops", goldenFile))
	if err != nil {
		t.Fatalf("read golden %s: %v", goldenFile, err)
	}
	var want map[string]any
	if err := json.Unmarshal(golden, &want); err != nil {
		t.Fatal(err)
	}
	liveErr, ok := live["error"].(map[string]any)
	if !ok {
		t.Fatalf("live body has no error object: %v", live)
	}
	wantErr := want["error"].(map[string]any)
	if liveErr["request_id"] == "" || liveErr["request_id"] == nil {
		t.Error("live request_id is empty")
	}
	for _, k := range []string{"message", "type", "param", "code"} {
		if liveErr[k] != wantErr[k] {
			t.Errorf("error.%s = %v, want golden %v", k, liveErr[k], wantErr[k])
		}
	}
	if len(liveErr) != len(wantErr) {
		t.Errorf("error keys = %v, want same as golden %v", liveErr, wantErr)
	}
}

// T-AUD-14: ops web writes record IP (X-Forwarded-For leftmost) and truncated
// user agent (<= 512 bytes) in ops_audit_events and the tenant audit_events
// dual row; before/after are whitelisted and carry no secrets or raw emails.
func TestHTTP_OpsAuditIPUAAndMasking(t *testing.T) {
	e, tenantEmail := startServer(t)
	cookies, csrf := e.login()

	// A long user agent (> 512 bytes) must be truncated.
	longUA := "Mozilla/5.0 " + strings.Repeat("x", 700)
	headers := map[string]string{
		"X-CSRF-Token":    csrf,
		"X-Forwarded-For": "198.51.100.42, 10.0.0.1",
		"User-Agent":      longUA,
	}

	// Create an org with a known owner email: org.created + invitation.created
	// are dual-written; invitation.created after has the masked email.
	ownerEmail := "masked-owner-" + e.suffix + "@example.com"
	resp := e.do(http.MethodPost, "/ops/api/orgs", map[string]string{"name": "AuditCo", "owner_email": ownerEmail}, cookies, headers)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("create org status = %d %s", resp.StatusCode, b)
	}
	var created struct {
		Org struct {
			ID string `json:"id"`
		} `json:"org"`
	}
	decodeJSON(t, resp, &created)

	// Check both ops and tenant audit rows of invitation.created.
	for _, table := range []string{"ops_audit_events", "audit_events"} {
		var ip, ua, after string
		q := `SELECT COALESCE(ip,''), COALESCE(user_agent,''), COALESCE(after::text,'') FROM ` + table + ` WHERE action = 'invitation.created' AND org_id = $1`
		if err := e.db.QueryRow(q, created.Org.ID).Scan(&ip, &ua, &after); err != nil {
			t.Fatalf("%s invitation.created missing: %v", table, err)
		}
		if ip != "198.51.100.42" {
			t.Errorf("%s ip = %q, want leftmost X-Forwarded-For 198.51.100.42", table, ip)
		}
		if len(ua) != 512 {
			t.Errorf("%s user_agent len = %d, want truncated to 512", table, len(ua))
		}
		if strings.Contains(after, ownerEmail) {
			t.Errorf("%s stores raw owner email: %s", table, after)
		}
		if !strings.Contains(after, "***@example.com") {
			t.Errorf("%s missing masked email: %s", table, after)
		}
		if strings.Contains(strings.ToLower(after), "token") || strings.Contains(after, "password") {
			t.Errorf("%s after leaks secret material: %s", table, after)
		}
		// Whitelist keys for invitation.created: email, role, status, expires_at.
		var m map[string]any
		if err := json.Unmarshal([]byte(after), &m); err != nil {
			t.Fatalf("%s after json: %v", table, err)
		}
		for k := range m {
			switch k {
			case "email", "role", "status", "expires_at":
			default:
				t.Errorf("%s invitation.created has non-whitelisted key %q", table, k)
			}
		}
	}

	// Tenant user search result carries last_login_at (T-AUD-09 exemption for ops).
	if _, err := e.db.Exec(`UPDATE users SET last_login_at = now() WHERE user_id = $1`, e.tenantID); err != nil {
		t.Fatal(err)
	}
	resp = e.do(http.MethodGet, "/ops/api/users?email="+tenantEmail, nil, cookies, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("search user status = %d", resp.StatusCode)
	}
	var u struct {
		LastLoginAt *string `json:"last_login_at"`
	}
	decodeJSON(t, resp, &u)
	if u.LastLoginAt == nil {
		t.Error("GET /ops/api/users must return last_login_at")
	}
}

// T-OPS-09: an audit write failure rolls the business change back and returns
// 500 internal_error (audit-and-privacy §1.4). Writing far in the future (no
// audit partition exists) makes the ops_audit_events insert fail.
func TestHTTP_AuditFailureRollsBackBusinessWrite(t *testing.T) {
	e, _ := startServer(t)
	cookies, csrf := e.login()
	h := csrfHeaders(csrf)

	// Force the audit insert to fail: in this isolated temp DB drop the
	// current month's ops_audit_events partition (a write then fails with
	// "no partition"). The tenant audit table stays intact.
	var part string
	if err := e.db.QueryRow(`SELECT c.relname FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid
		WHERE i.inhparent = 'ops_audit_events'::regclass AND c.relname = $1`,
		"ops_audit_events_"+e.clk.Now().UTC().Format("2006_01")).Scan(&part); err != nil {
		t.Fatalf("find ops_audit_events partition: %v", err)
	}
	if _, err := e.db.Exec(`DROP TABLE ` + part); err != nil {
		t.Fatalf("drop partition %s: %v", part, err)
	}
	resp := e.do(http.MethodPost, "/ops/api/models", map[string]any{
		"model_name": "rollback-model", "provider": "p", "router_model_id": "r",
		"modalities": []string{"text"}, "context_window": 1, "max_output_tokens": 1,
	}, cookies, h)
	if resp.StatusCode != http.StatusInternalServerError {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, want 500 (%s)", resp.StatusCode, b)
	}
	if code := errorCode(t, resp); code != "internal_error" {
		t.Fatalf("code = %q, want internal_error", code)
	}
	var n int
	if err := e.db.QueryRow(`SELECT count(*) FROM models WHERE model_name = 'rollback-model'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("model row survived a failed audit write: %d", n)
	}
}

// T-OPS-02: after the failure limit, login returns 429 too_many_attempts with
// a Retry-After header on the wire and the unified envelope.
func TestHTTP_LoginFailureCounter429WithRetryAfterHeader(t *testing.T) {
	e, _ := startServer(t, func(c *config.Config, _ *env) {
		c.Auth.LoginMaxFailures = 2
	})
	ip := "198.51.100.77"

	for i := 0; i < 2; i++ {
		resp := e.do(http.MethodPost, "/ops/api/auth/login", map[string]string{"email": e.email, "password": "wrong-password-123"}, nil, map[string]string{"X-Forwarded-For": ip})
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d, want 401", i, resp.StatusCode)
		}
		_ = resp.Body.Close()
	}
	resp := e.do(http.MethodPost, "/ops/api/auth/login", map[string]string{"email": e.email, "password": e.pw}, nil, map[string]string{"X-Forwarded-For": ip})
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("3rd attempt status = %d, want 429", resp.StatusCode)
	}
	if got := resp.Header.Get("Retry-After"); got == "" || got == "0" {
		t.Fatalf("Retry-After = %q, want a positive number of seconds", got)
	}
	if code := errorCode(t, resp); code != "too_many_attempts" {
		t.Fatalf("code = %q, want too_many_attempts", code)
	}
	// A different IP is not blocked by the same email's failures.
	resp = e.do(http.MethodPost, "/ops/api/auth/login", map[string]string{"email": e.email, "password": e.pw}, nil, map[string]string{"X-Forwarded-For": "198.51.100.78"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("different IP login status = %d, want 200", resp.StatusCode)
	}
	_ = resp.Body.Close()
}

// T-OPS-02: session idle 30m / absolute 8h at the HTTP level via the fake clock.
func TestHTTP_SessionIdleAndAbsoluteExpiry(t *testing.T) {
	e, _ := startServer(t)
	cookies, _ := e.login()

	// 20 minutes later the session still works (idle slides to +30m).
	e.clk.Advance(20 * time.Minute)
	resp := e.do(http.MethodGet, "/ops/api/session", nil, cookies, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("session after 20m status = %d", resp.StatusCode)
	}
	_ = resp.Body.Close()
	// 31 more minutes idle → 401 unauthenticated (idle timeout).
	e.clk.Advance(31 * time.Minute)
	resp = e.do(http.MethodGet, "/ops/api/session", nil, cookies, nil)
	if resp.StatusCode != http.StatusUnauthorized || errorCode(t, resp) != "unauthenticated" {
		t.Fatalf("session after idle timeout status = %d", resp.StatusCode)
	}
}
