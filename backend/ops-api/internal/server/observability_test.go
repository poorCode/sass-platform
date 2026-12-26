package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/metrics"
	"github.com/poorCode/sass-platform/backend/internal/obslog"
	"github.com/poorCode/sass-platform/backend/internal/otelx"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/zeromicro/go-zero/core/logx"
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

// T-OBS-02: an ops request emits one summary log with request_id, endpoint,
// status and latency; a failed login adds error_code and an error log line;
// passwords and cookies never appear.
func TestOBS_OpsSummaryLogAndNoCredentialLeak(t *testing.T) {
	e, _ := startServer(t)
	buf := captureLogx(t)
	resp := e.do(http.MethodPost, "/ops/api/auth/login", map[string]any{"email": e.email, "password": "wrong-password-zzz"}, nil, nil)
	body := readAllBody(t, resp)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d body = %s", resp.StatusCode, body)
	}
	reqID := resp.Header.Get("x-request-id")
	entries := buf.lines(t)
	var summary map[string]any
	errors := 0
	for _, l := range entries {
		if l["msg"] == obslog.SummaryMessage {
			summary = l
		}
		if l["level"] == "error" {
			errors++
		}
	}
	if summary == nil {
		t.Fatalf("no summary log: %s", buf.String())
	}
	if summary["request_id"] != reqID || summary["service"] != "ops-api" {
		t.Errorf("summary = %v (req=%s)", summary, reqID)
	}
	if summary["endpoint"] != "/ops/api/auth/login" || summary["http_status"] != float64(401) {
		t.Errorf("summary = %v", summary)
	}
	if summary["error_code"] != "invalid_credentials" {
		t.Errorf("error_code = %v", summary["error_code"])
	}
	if errors < 1 {
		t.Errorf("expected an error log line for failed request")
	}
	if _, ok := summary["latency_ms"]; !ok {
		t.Error("latency_ms missing")
	}
	raw := buf.String()
	for _, banned := range []string{"wrong-password-zzz", e.pw, "__Host-ops_session"} {
		if strings.Contains(raw, banned) {
			t.Errorf("leaked %q into logs: %s", banned, raw)
		}
	}
}

// T-OBS-03: /ops/api handlers run in a server span whose name is route
// labelled; the request_id attribute is attached.
func TestOBS_OpsServerSpan(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	shutdown, err := otelx.SetupWithExporter(otelx.Config{ServiceName: "ops-api", SamplingRatio: 1.0}, exp)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = shutdown(context.Background()) })
	e, _ := startServer(t)
	exp.Reset()

	resp := e.do(http.MethodGet, "/healthz", nil, nil, nil)
	_ = readAllBody(t, resp)
	var server tracetest.SpanStub
	for _, s := range exp.GetSpans() {
		if s.SpanKind == trace.SpanKindServer {
			server = s
		}
	}
	if server.Name != "GET /healthz" {
		t.Fatalf("server span = %q", server.Name)
	}
	attrs := map[string]string{}
	for _, a := range server.Attributes {
		attrs[string(a.Key)] = a.Value.Emit()
	}
	if attrs["http.status_code"] != "200" || !strings.HasPrefix(attrs["request_id"], "req_") {
		t.Errorf("attrs = %v", attrs)
	}
}

func readAllBody(t *testing.T, resp *http.Response) []byte {
	t.Helper()
	defer resp.Body.Close()
	var b bytes.Buffer
	if _, err := b.ReadFrom(resp.Body); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// Review A22: ops-api requests are counted in ops_api_requests_total, not in
// console_api_requests_total (ops-api is not the control plane).
func TestOBS_OpsRequestsUseOwnMetric(t *testing.T) {
	e, _ := startServer(t)
	consoleBefore := testutil.ToFloat64(metrics.Default().ConsoleRequests.WithLabelValues("/healthz", "2xx"))
	resp := e.do(http.MethodGet, "/healthz", nil, nil, nil)
	_ = readAllBody(t, resp)
	consoleAfter := testutil.ToFloat64(metrics.Default().ConsoleRequests.WithLabelValues("/healthz", "2xx"))
	if consoleAfter != consoleBefore {
		t.Fatalf("console_api_requests_total changed by ops-api request: %v -> %v", consoleBefore, consoleAfter)
	}
	if got := testutil.ToFloat64(metrics.Default().OpsRequests.WithLabelValues("/healthz", "2xx")); got < 1 {
		t.Fatalf("ops_api_requests_total{/healthz,2xx} = %v, want >= 1", got)
	}
}
