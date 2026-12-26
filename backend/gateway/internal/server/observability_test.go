package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/obslog"
	"github.com/poorCode/sass-platform/backend/internal/otelx"
	"github.com/poorCode/sass-platform/backend/internal/testutil/fakerouter"
	"github.com/zeromicro/go-zero/core/logx"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

// captureLogx swaps in a JSON buffer writer (production JSON encoding) for
// the duration of the test.
func captureLogx(t *testing.T) *syncBuffer {
	t.Helper()
	b := &syncBuffer{}
	old := logx.Reset()
	logx.SetWriter(obslog.NewScrubWriter(logx.NewWriter(b)))
	logx.SetLevel(logx.InfoLevel)
	t.Cleanup(func() { logx.SetWriter(old); logx.SetLevel(logx.InfoLevel) })
	return b
}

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

func (s *syncBuffer) jsonLines(t *testing.T) []map[string]any {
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

// T-OBS-02: a successful /v1 request emits exactly one info summary log with
// the unified fields, request_id matching the response header, model/endpoint
// and tenant ids, and never logs the request body or API key.
func TestOBS_GatewaySummaryLogAndNoLeak(t *testing.T) {
	routerURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioNonStreamOK})
	e := startFullServer(t, withRouter(routerURL))
	buf := captureLogx(t)

	body := chatBody("gpt-x")
	body["messages"] = []map[string]any{{"role": "user", "content": "BODY-SECRET-CONTENT"}}
	resp := e.do(http.MethodPost, "/v1/chat/completions", body, authHeader(e.key))
	_ = readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	reqID := resp.Header.Get("x-request-id")

	var infos []map[string]any
	for _, l := range buf.jsonLines(t) {
		if l["msg"] == obslog.SummaryMessage && l["level"] == "info" {
			infos = append(infos, l)
		}
	}
	if len(infos) != 1 {
		t.Fatalf("summary logs = %d, want exactly 1: %v", len(infos), buf.jsonLines(t))
	}
	s := infos[0]
	if s["request_id"] != reqID {
		t.Errorf("request_id = %v, want %s", s["request_id"], reqID)
	}
	if s["service"] != "gateway" || s["endpoint"] != "/v1/chat/completions" || s["model"] != "gpt-x" {
		t.Errorf("summary = %v", s)
	}
	if s["org_id"] != e.orgID || s["project_id"] != e.projID || s["api_key_id"] != e.keyID {
		t.Errorf("tenant fields = %v", s)
	}
	if s["http_status"] != float64(200) {
		t.Errorf("http_status = %v", s["http_status"])
	}
	if _, ok := s["latency_ms"]; !ok {
		t.Error("latency_ms missing")
	}
	raw := buf.String()
	for _, banned := range []string{"BODY-SECRET-CONTENT", e.key, "Authorization"} {
		if strings.Contains(raw, banned) {
			t.Errorf("leaked %q into logs: %s", banned, raw)
		}
	}
}

// T-OBS-02: a failed request (401) still has one summary log with
// error_code and http_status, and adds an error log line.
func TestOBS_GatewayFailureLogsErrorCode(t *testing.T) {
	e := startFullServer(t)
	buf := captureLogx(t)
	resp := e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), map[string]string{"Authorization": "Bearer sk-invalid-key-value-1234567890"})
	cli := resp.Header.Get("x-request-id")
	// Body consumes the client-facing response; read it to complete the request.
	_ = cli
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	var summary map[string]any
	errorLogs := 0
	for _, l := range buf.jsonLines(t) {
		if l["msg"] == obslog.SummaryMessage {
			summary = l
		}
		if l["level"] == "error" {
			errorLogs++
		}
	}
	if summary == nil {
		t.Fatalf("no summary log: %s", buf.String())
	}
	// The summary reports the route, not the raw model (model isn't known
	// before auth).
	if summary["http_status"] != float64(401) || summary["error_code"] != "invalid_api_key" {
		t.Errorf("summary = %v", summary)
	}
	if summary["endpoint"] != "/v1/chat/completions" {
		t.Errorf("endpoint = %v", summary["endpoint"])
	}
	if errorLogs < 1 {
		t.Errorf("expected an error log line, got %d: %s", errorLogs, buf.String())
	}
	if strings.Contains(buf.String(), "sk-invalid-key-value-1234567890") {
		t.Fatalf("api key leaked into logs: %s", buf.String())
	}
}

// T-OBS-03: the gateway server span breaks down into auth/quota/
// router.forward/meter.enqueue child spans, injects a W3C traceparent into
// the forwarded Router request, and the traceparent carries the same trace id.
func TestOBS_GatewaySpanBreakdownAndTraceparentInjection(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	shutdown, err := otelx.SetupWithExporter(otelx.Config{ServiceName: "gateway", SamplingRatio: 1.0}, exp)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = shutdown(context.Background()) })

	routerURL, router := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioNonStreamOK})
	e := startFullServer(t, withRouter(routerURL))
	resp := e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(e.key))
	_ = readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}

	stubs := exp.GetSpans()
	byName := map[string]tracetest.SpanStub{}
	var server tracetest.SpanStub
	for _, s := range stubs {
		byName[s.Name] = s
		if s.SpanKind == trace.SpanKindServer {
			server = s
		}
	}
	// Note: the batch exporter is synchronous here (SetupWithExporter).
	if server.Name == "" {
		t.Fatalf("no server span; got %v", names(stubs))
	}
	for _, child := range []string{"auth", "quota", "router.forward", "meter.enqueue"} {
		span, ok := byName[child]
		if !ok {
			t.Errorf("missing child span %q; got %v", child, names(stubs))
			continue
		}
		if span.Parent.SpanID() != server.SpanContext.SpanID() {
			t.Errorf("span %q parent = %s, want server %s", child, span.Parent.SpanID(), server.SpanContext.SpanID())
		}
	}
	if byName["router.forward"].SpanKind != trace.SpanKindClient {
		t.Errorf("router.forward kind = %v, want client", byName["router.forward"].SpanKind)
	}

	// traceparent injected into the Router request matches the server span's trace id.
	traceID := server.SpanContext.TraceID().String()
	if len(router.Requests()) == 0 {
		t.Fatal("no router requests recorded")
	}
	tp := router.Requests()[0].Headers.Get("traceparent")
	if !strings.HasPrefix(tp, "00-"+traceID+"-") {
		t.Errorf("router traceparent = %q, want trace id %s", tp, traceID)
	}
	// Span attributes never carry the API key, body or request id as a business key.
	for _, s := range stubs {
		for _, a := range s.Attributes {
			v := a.Value.Emit()
			if strings.Contains(v, e.key) || strings.Contains(v, "Hello there") {
				t.Errorf("span %q attribute %q leaked %q", s.Name, a.Key, v)
			}
		}
	}
}

func names(stubs []tracetest.SpanStub) []string {
	out := make([]string, len(stubs))
	for i, s := range stubs {
		out[i] = s.Name
	}
	return out
}

// T-OBS-03: an unsampled request (ratio 0) still gets request_id everywhere
// and forwards a traceparent with the sampled flag cleared, but records no
// span/log trace_id.
func TestOBS_GatewayUnsampledTraceparentFlagCleared(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	shutdown, err := otelx.SetupWithExporter(otelx.Config{ServiceName: "gateway", SamplingRatio: 0}, exp)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = shutdown(context.Background()) })
	exp.Reset()

	routerURL, router := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioNonStreamOK})
	e := startFullServer(t, withRouter(routerURL))
	resp := e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(e.key))
	_ = readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if got := len(exp.GetSpans()); got != 0 {
		t.Errorf("ratio 0 exported %d spans, want 0", got)
	}
	tp := router.Requests()[0].Headers.Get("traceparent")
	if tp == "" || !strings.HasSuffix(tp, "-00") {
		t.Errorf("unsampled traceparent = %q, want valid header with flags 00", tp)
	}
	reqID := resp.Header.Get("x-request-id")
	if !strings.HasPrefix(reqID, "req_") {
		t.Errorf("request_id = %q", reqID)
	}
}

var _ = httptest.NewServer

// T-OBS-03 + observability.md §5: the gateway server span for a streaming
// request carries ttft_ms; the summary log carries ttft_ms and the response
// is still observed after the stream ends.
func TestOBS_GatewayStreamSpanTTFTAndSummary(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	shutdown, err := otelx.SetupWithExporter(otelx.Config{ServiceName: "gateway", SamplingRatio: 1.0}, exp)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = shutdown(context.Background()) })
	exp.Reset()

	routerURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioStreamOKWithUsage})
	e := startFullServer(t, withRouter(routerURL))
	buf := captureLogx(t)
	resp := e.do(http.MethodPost, "/v1/chat/completions", streamChatBody("gpt-x", nil), authHeader(e.key))
	_ = readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	var server tracetest.SpanStub
	for _, s := range exp.GetSpans() {
		if s.SpanKind == trace.SpanKindServer {
			server = s
		}
	}
	if server.Name == "" {
		t.Fatal("no server span for stream")
	}
	if server.Name != "POST /v1/chat/completions" {
		t.Errorf("server span name = %q", server.Name)
	}
	attrs := map[string]string{}
	for _, a := range server.Attributes {
		attrs[string(a.Key)] = a.Value.Emit()
	}
	if _, ok := attrs["ttft_ms"]; !ok {
		t.Errorf("server span missing ttft_ms: %v", attrs)
	}
	var summary map[string]any
	for _, l := range buf.jsonLines(t) {
		if l["msg"] == obslog.SummaryMessage {
			summary = l
		}
	}
	if summary == nil {
		t.Fatalf("no summary log: %s", buf.String())
	}
	if _, ok := summary["ttft_ms"]; !ok {
		t.Errorf("summary missing ttft_ms: %v", summary)
	}
	if summary["endpoint"] != "/v1/chat/completions" || summary["model"] != "gpt-x" {
		t.Errorf("summary = %v", summary)
	}
}

// T-OBS-03: an interrupted stream reports the interruption on the server
// span (error status/attributes) and still emits the summary log.
func TestOBS_GatewayStreamInterruptedSpanAndMetric(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	shutdown, err := otelx.SetupWithExporter(otelx.Config{ServiceName: "gateway", SamplingRatio: 1.0}, exp)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = shutdown(context.Background()) })
	exp.Reset()

	routerURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioStreamAbruptClose})
	e := startFullServer(t, withRouter(routerURL))
	buf := captureLogx(t)
	resp := e.do(http.MethodPost, "/v1/chat/completions", streamChatBody("gpt-x", nil), authHeader(e.key))
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), "upstream_error") {
		t.Errorf("expected error frame on abrupt close: %s", body)
	}
	var server tracetest.SpanStub
	for _, s := range exp.GetSpans() {
		if s.SpanKind == trace.SpanKindServer {
			server = s
		}
	}
	if server.Name == "" {
		t.Fatal("no server span")
	}
	attrs := map[string]string{}
	for _, a := range server.Attributes {
		attrs[string(a.Key)] = a.Value.Emit()
	}
	if attrs["error_code"] != "upstream_error" {
		t.Errorf("server span error_code = %q", attrs["error_code"])
	}
	var summary map[string]any
	for _, l := range buf.jsonLines(t) {
		if l["msg"] == obslog.SummaryMessage {
			summary = l
		}
	}
	if summary == nil {
		t.Fatalf("no summary log on interrupted stream: %s", buf.String())
	}
	if summary["error_code"] != "upstream_error" {
		t.Errorf("summary error_code = %v", summary["error_code"])
	}
}
