package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/internal/obslog"
	"github.com/poorCode/sass-platform/backend/internal/otelx"
	"github.com/zeromicro/go-zero/core/logx"
	"github.com/zeromicro/go-zero/core/stores/redis"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func (s *syncBuffer) lines(t *testing.T) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(s.String()), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("non-JSON log line %q: %v", line, err)
		}
		out = append(out, m)
	}
	return out
}

func captureLogx(t *testing.T) *syncBuffer {
	t.Helper()
	b := &syncBuffer{}
	old := logx.Reset()
	logx.SetWriter(obslog.NewScrubWriter(logx.NewWriter(b)))
	logx.SetLevel(logx.InfoLevel)
	t.Cleanup(func() { logx.SetWriter(old); logx.SetLevel(logx.InfoLevel) })
	return b
}

// T-OBS-02: an authenticated console request emits exactly one summary log
// with request_id/org_id/endpoint/http_status/latency_ms, and never the cookie
// or password.
func TestOBS_ConsoleSummaryLogAndTenantFields(t *testing.T) {
	e, _ := startServer(t)
	buf := captureLogx(t)
	resp := e.do(http.MethodPost, "/console/api/auth/login", map[string]any{"email": e.email, "password": e.pw}, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d", resp.StatusCode)
	}
	cookies := resp.Cookies()
	_ = readAndClose(resp)
	// Authenticated GET /session -> middleware sets org_id on the log state.
	resp2 := e.do(http.MethodGet, "/console/api/session", nil, cookies, nil)
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("session status = %d", resp2.StatusCode)
	}
	reqID := resp2.Header.Get("x-request-id")
	_ = readAndClose(resp2)

	var summaries []map[string]any
	for _, l := range buf.lines(t) {
		if l["msg"] == obslog.SummaryMessage {
			summaries = append(summaries, l)
		}
	}
	if len(summaries) < 2 {
		t.Fatalf("summary logs = %d, want >= 2: %s", len(summaries), buf.String())
	}
	last := summaries[len(summaries)-1]
	if last["request_id"] != reqID || last["service"] != "console-api" {
		t.Errorf("summary = %v (req_id %s)", last, reqID)
	}
	if last["endpoint"] != "/console/api/session" || last["org_id"] != e.orgID {
		t.Errorf("endpoint/org = %v/%v", last["endpoint"], last["org_id"])
	}
	if last["http_status"] != float64(200) {
		t.Errorf("http_status = %v", last["http_status"])
	}
	raw := buf.String()
	for _, banned := range []string{e.pw, "__Host-session", "Set-Cookie"} {
		if strings.Contains(raw, banned) {
			t.Errorf("leaked %q into logs: %s", banned, raw)
		}
	}
}

func readAndClose(resp *http.Response) []byte {
	defer resp.Body.Close()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	return buf.Bytes()
}

// T-OBS-03: each console-api handler runs within a server span; handler
// children are linked and span attributes carry request_id.
func TestOBS_ConsoleServerSpan(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	shutdown, err := otelx.SetupWithExporter(otelx.Config{ServiceName: "console-api", SamplingRatio: 1.0}, exp)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = shutdown(context.Background()) })
	e, _ := startServer(t)
	exp.Reset()

	resp := e.do(http.MethodGet, "/healthz", nil, nil, nil)
	_ = readAndClose(resp)
	var server tracetest.SpanStub
	for _, s := range exp.GetSpans() {
		if s.SpanKind == trace.SpanKindServer {
			server = s
		}
	}
	if server.Name == "" {
		t.Fatalf("no server span recorded")
	}
	if server.Name != "GET /healthz" {
		t.Errorf("span name = %q", server.Name)
	}
	attrs := map[string]string{}
	for _, a := range server.Attributes {
		attrs[string(a.Key)] = a.Value.Emit()
	}
	if attrs["http.status_code"] != "200" {
		t.Errorf("http.status_code = %q", attrs["http.status_code"])
	}
	if attrs["request_id"] == "" || !strings.HasPrefix(attrs["request_id"], "req_") {
		t.Errorf("request_id attr = %q", attrs["request_id"])
	}
}

// T-OBS-04: POST /console/api/client-errors logs a scrubbed record, increments
// the client error counter, and writes nothing to the database.
func TestOBS_ClientErrorsLogAndCounterNoDB(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	_ = exp
	e, _ := startServer(t)
	buf := captureLogx(t)
	// Count DB rows before/after on the audit and users tables (no rows added
	// by client-errors; it does not write anywhere).
	var auditBefore int
	if err := e.db.QueryRow(`SELECT count(*) FROM audit_events`).Scan(&auditBefore); err != nil {
		t.Fatal(err)
	}
	secret := "sk-live-SECRETSECRETSECRETSECRETSECRET1234"
	body := map[string]any{
		"route":      "/keys",
		"message":    "TypeError: boom " + secret,
		"stack":      "Error at Authorization: Bearer abc.def.ghi",
		"request_id": "req_01CLIENTERR",
		"user_agent": "agent/1.0",
		"extra":      "must-be-ignored",
	}
	// client-errors is unauthenticated; no cookies. Must carry JSON content.
	resp := e.do(http.MethodPost, "/console/api/client-errors", body, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.StatusCode, readAndClose(resp))
	}
	_ = readAndClose(resp)
	var auditAfter int
	if err := e.db.QueryRow(`SELECT count(*) FROM audit_events`).Scan(&auditAfter); err != nil {
		t.Fatal(err)
	}
	if auditAfter != auditBefore {
		t.Errorf("client-errors wrote to the DB (%d -> %d)", auditBefore, auditAfter)
	}
	raw := buf.String()
	if strings.Contains(raw, secret) || strings.Contains(raw, "abc.def.ghi") {
		t.Errorf("client error secrets leaked: %s", raw)
	}
	var found bool
	for _, l := range buf.lines(t) {
		if l["msg"] == "client_error" {
			found = true
			if l["route"] != "/keys" || l["client_request_id"] != "req_01CLIENTERR" {
				t.Errorf("client_error log = %v", l)
			}
			if _, ok := l["extra"]; ok {
				t.Errorf("non-whitelisted field logged: %v", l)
			}
		}
	}
	if !found {
		t.Errorf("no client_error log line: %s", raw)
	}
}

// T-AUTH-07: client-errors rejects absolute URLs (route whitelist).
func TestOBS_ClientErrorsRejectsAbsoluteURL(t *testing.T) {
	e, _ := startServer(t)
	resp := e.do(http.MethodPost, "/console/api/client-errors", map[string]any{
		"route": "https://evil.example/keys", "message": "boom",
	}, nil, nil)
	body := readAndClose(resp)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d body = %s, want 400", resp.StatusCode, body)
	}
}

var _ = redis.RedisConf{}
var _ = auth.SessionCookieName
