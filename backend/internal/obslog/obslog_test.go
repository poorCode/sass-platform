package obslog_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/obslog"
	"github.com/poorCode/sass-platform/backend/internal/redact"
	"github.com/poorCode/sass-platform/backend/internal/reqid"
	"github.com/zeromicro/go-zero/core/logx"
	"github.com/zeromicro/go-zero/rest"
	"github.com/zeromicro/go-zero/rest/pathvar"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestMain(m *testing.M) {
	// Apply the unified LogConf through logx.SetUp once for the test binary so
	// the JSON keys (ts, msg, trace_id, span_id) match production.
	conf := logx.LogConf{Mode: "console", Level: "info"}
	obslog.ApplyLogConf(&conf, "obslog-test")
	if err := logx.SetUp(conf); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

// logBuffer is a concurrency-safe capture sink for logx JSON lines.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *logBuffer) raw() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *logBuffer) entries(t *testing.T) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(b.raw()), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("log line is not JSON: %q: %v", line, err)
		}
		out = append(out, m)
	}
	return out
}

func (b *logBuffer) reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Reset()
}

// captureLogs installs a JSON logx writer writing into a buffer and restores
// the previous writer at test cleanup.
func captureLogs(t *testing.T) *logBuffer {
	t.Helper()
	b := &logBuffer{}
	old := logx.Reset()
	logx.SetWriter(logx.NewWriter(b))
	logx.SetLevel(logx.InfoLevel)
	t.Cleanup(func() {
		logx.SetWriter(old)
		logx.SetLevel(logx.InfoLevel)
	})
	return b
}

// withSpan attaches a recording OTel span to ctx so logx writes trace_id/span_id.
func withSpan(t *testing.T, ctx context.Context) context.Context {
	t.Helper()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(tracetest.NewInMemoryExporter()))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })
	ctx, span := tp.Tracer("obslog-test").Start(ctx, "test")
	t.Cleanup(func() { span.End() })
	return ctx
}

func TestApplyLogConf_JSONKeysAndServiceField(t *testing.T) {
	var conf logx.LogConf
	obslog.ApplyLogConf(&conf, "gateway")
	if conf.Encoding != "json" {
		t.Fatalf("Encoding = %q, want json", conf.Encoding)
	}
	if conf.ServiceName != "gateway" {
		t.Fatalf("ServiceName = %q", conf.ServiceName)
	}
	if conf.FieldKeys.TimestampKey != "ts" || conf.FieldKeys.ContentKey != "msg" ||
		conf.FieldKeys.TraceKey != "trace_id" || conf.FieldKeys.SpanKey != "span_id" {
		t.Fatalf("FieldKeys = %+v", conf.FieldKeys)
	}
	// An explicit level/mode is preserved.
	conf = logx.LogConf{Mode: "console", Level: "error", Encoding: "json"}
	obslog.ApplyLogConf(&conf, "ops-api")
	if conf.Level != "error" || conf.Mode != "console" {
		t.Fatalf("ApplyLogConf overrode explicit mode/level: %+v", conf)
	}
	// Default level is info.
	conf = logx.LogConf{}
	obslog.ApplyLogConf(&conf, "console-api")
	if conf.Level != "info" || conf.Mode != "console" {
		t.Fatalf("defaults = %+v", conf)
	}
}

func TestMiddleware_OneSummaryInfoLogWithUnifiedFields(t *testing.T) {
	buf := captureLogs(t)

	mw := obslog.Middleware("gateway")
	h := mw(func(w http.ResponseWriter, r *http.Request) {
		obslog.SetTenant(r.Context(), "org_1", "prj_1", "key_1")
		obslog.SetModel(r.Context(), "gpt-x")
		obslog.SetTTFT(r.Context(), 42)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-x","secret":"body-content"}`))
	ctx := reqid.WithContext(req.Context(), "req_01TEST")
	ctx = withSpan(t, ctx)
	ctx = reqid.WithContext(ctx, "req_01TEST")
	req = req.WithContext(ctx)
	rec := httptest.NewRecorder()
	h(rec, req)

	entries := buf.entries(t)
	var infos []map[string]any
	for _, e := range entries {
		if e["level"] == "info" {
			infos = append(infos, e)
		}
	}
	if len(infos) != 1 {
		t.Fatalf("info summary logs = %d, want 1: %v", len(infos), entries)
	}
	info := infos[0]
	for _, key := range []string{"ts", "level", "service", "msg", "trace_id", "span_id", "request_id",
		"org_id", "project_id", "api_key_id", "model", "endpoint", "http_status", "latency_ms", "ttft_ms"} {
		if _, ok := info[key]; !ok {
			t.Errorf("summary log missing field %q: %v", key, info)
		}
	}
	if info["service"] != "gateway" {
		t.Errorf("service = %v", info["service"])
	}
	if info["request_id"] != "req_01TEST" {
		t.Errorf("request_id = %v", info["request_id"])
	}
	if info["endpoint"] != "/v1/chat/completions" {
		t.Errorf("endpoint = %v", info["endpoint"])
	}
	if info["model"] != "gpt-x" || info["org_id"] != "org_1" || info["project_id"] != "prj_1" || info["api_key_id"] != "key_1" {
		t.Errorf("tenant fields = %v", info)
	}
	if info["http_status"] != float64(200) {
		t.Errorf("http_status = %v", info["http_status"])
	}
	if info["ttft_ms"] != float64(42) {
		t.Errorf("ttft_ms = %v", info["ttft_ms"])
	}
	// The request body must never appear in any log line.
	if raw := buf.raw(); strings.Contains(raw, "body-content") || strings.Contains(raw, `"secret"`) {
		t.Errorf("request body leaked into logs: %s", raw)
	}

	// Optionally-present fields are omitted when unset.
	buf.reset()
	h2 := mw(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	h2(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/healthz", nil))
	entries = buf.entries(t)
	if len(entries) != 1 {
		t.Fatalf("healthz logs = %v", entries)
	}
	for _, absent := range []string{"org_id", "project_id", "api_key_id", "model", "error_code", "ttft_ms"} {
		if _, ok := entries[0][absent]; ok {
			t.Errorf("unset field %q should be omitted: %v", absent, entries[0])
		}
	}
}

func TestMiddleware_FailureAddsErrorLogWithScrubbedInternalDetail(t *testing.T) {
	buf := captureLogs(t)
	apiKey := "sk-" + strings.Repeat("B", 32)
	mw := obslog.Middleware("console-api")
	h := mw(func(w http.ResponseWriter, r *http.Request) {
		obslog.SetErrorCode(r.Context(), "internal_error")
		obslog.RecordError(r.Context(), errors.New("db failed with key "+apiKey+" Authorization: Bearer abc.def.ghi"))
		obslog.SetEndpoint(r.Context(), "/console/api/keys")
		w.WriteHeader(http.StatusInternalServerError)
	})
	req := httptest.NewRequest(http.MethodPost, "/console/api/keys", strings.NewReader(`{"password":"hunter2-secret"}`))
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Cookie", "__Host-session=cookie-secret-value")
	req.Header.Set("X-CSRF-Token", "csrf-secret-token")
	req.Header.Set("User-Agent", "test-agent/1.0")
	req = req.WithContext(reqid.WithContext(req.Context(), "req_01FAIL"))
	h(httptest.NewRecorder(), req)

	entries := buf.entries(t)
	var infos, errs []map[string]any
	for _, e := range entries {
		switch e["level"] {
		case "info":
			infos = append(infos, e)
		case "error":
			errs = append(errs, e)
		}
	}
	if len(infos) != 1 {
		t.Fatalf("info logs = %d, want 1: %v", len(infos), entries)
	}
	if len(errs) != 1 {
		t.Fatalf("error logs = %d, want 1: %v", len(errs), entries)
	}
	if infos[0]["error_code"] != "internal_error" || infos[0]["http_status"] != float64(500) {
		t.Errorf("summary fields = %v", infos[0])
	}
	detail, _ := errs[0]["error"].(string)
	if !strings.Contains(detail, redact.Placeholder) {
		t.Errorf("error detail not scrubbed: %v", errs[0])
	}
	raw := buf.raw()
	for _, banned := range []string{apiKey, "abc.def.ghi", "hunter2-secret", "cookie-secret-value", "csrf-secret-token", "test-agent/1.0"} {
		if strings.Contains(raw, banned) {
			t.Errorf("secret/header %q leaked into logs: %s", banned, raw)
		}
	}
}

func TestMiddleware_PreservesFlusherAndImplicit200(t *testing.T) {
	buf := captureLogs(t)
	mw := obslog.Middleware("gateway")
	var flushed bool
	h := mw(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("data: chunk\n\n"))
		f, ok := w.(http.Flusher)
		if !ok {
			t.Fatal("wrapped writer does not implement http.Flusher")
		}
		f.Flush()
		flushed = true
	})
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	if !flushed || !rec.Flushed {
		t.Fatal("flush was not forwarded")
	}
	entries := buf.entries(t)
	if len(entries) != 1 || entries[0]["http_status"] != float64(200) {
		t.Fatalf("entries = %v", entries)
	}
}

func TestFieldsAndEmitSummary_ScrubsSensitiveValues(t *testing.T) {
	buf := captureLogs(t)
	ctx, f := obslog.WithFields(context.Background())
	obslog.SetModel(ctx, "gpt-x")
	obslog.SetString(ctx, "custom", "Bearer token-value-12345")
	obslog.SetString(ctx, "empty", "")
	snap := f.Snapshot()
	if _, ok := snap["empty"]; ok {
		t.Error("SetString empty value should be omitted")
	}
	if snap["model"] != "gpt-x" {
		t.Errorf("snapshot = %v", snap)
	}
	obslog.EmitSummary(ctx, "gateway", 200, 3)
	entries := buf.entries(t)
	if len(entries) != 1 {
		t.Fatalf("entries = %v", entries)
	}
	if strings.Contains(buf.raw(), "token-value-12345") {
		t.Fatalf("sensitive value not scrubbed: %s", buf.raw())
	}
	if entries[0]["model"] != "gpt-x" {
		t.Errorf("model = %v", entries[0]["model"])
	}
}

func TestMiddleware_RedactsTokenPathAndHooksFire(t *testing.T) {
	buf := captureLogs(t)
	var started, finished int
	mw := obslog.Middleware("console-api",
		obslog.WithOnStart(func(endpoint string) {
			started++
			if endpoint == "" {
				t.Error("empty endpoint")
			}
		}),
		obslog.WithOnFinish(func(s obslog.Summary) {
			finished++
			if s.HTTPStatus != 400 || s.Endpoint == "" {
				t.Errorf("summary = %+v", s)
			}
		}),
	)
	h := mw(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadRequest) })
	h(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/invite/AbCdEf1234567890123456789012345678901234", nil))
	if started != 1 || finished != 1 {
		t.Fatalf("hooks: started=%d finished=%d", started, finished)
	}
	if strings.Contains(buf.raw(), "AbCdEf1234567890123456789012345678901234") {
		t.Fatalf("invite token leaked into logs: %s", buf.raw())
	}
}

func TestScrubWriter_ScrubsEveryLevel(t *testing.T) {
	buf := captureLogs(t)
	w := obslog.NewScrubWriter(logx.NewWriter(buf))
	secret := "sk-" + strings.Repeat("Z", 32)
	w.Info("info "+secret, logx.Field("k", "Bearer abcdef.ghijkl"))
	w.Error("err", logx.Field("password", "p"+secret))
	w.Slow("slow", logx.Field("x", errors.New("Cookie: a=b")))
	raw := buf.raw()
	for _, banned := range []string{"sk-ZZZ", "abcdef.ghijkl", "Cookie: a=b"} {
		if strings.Contains(raw, banned) {
			t.Errorf("ScrubWriter leaked %q: %s", banned, raw)
		}
	}
	if !strings.Contains(raw, redact.Placeholder) {
		t.Errorf("expected redaction placeholder: %s", raw)
	}
}

func TestAddServiceFields_AddsServiceOnce(t *testing.T) {
	buf := captureLogs(t)
	obslog.AddServiceFields("usage")
	obslog.AddServiceFields("usage")
	logx.Infow("hello")
	entries := buf.entries(t)
	if len(entries) != 1 {
		t.Fatalf("entries = %v", entries)
	}
	if entries[0]["service"] != "usage" {
		t.Errorf("service global field = %v", entries[0])
	}
	if got := obslog.TrimPath(""); got != "/" {
		t.Errorf("TrimPath(\"\") = %q", got)
	}
}

func TestRouteLabel_CollapsesIDsAndTokens(t *testing.T) {
	cases := map[string]string{
		"/v1/chat/completions": "/v1/chat/completions",
		"/console/api/projects/prj_01HZY4V7CQ3G8K5N2M9T1R6S5B/keys": "/console/api/projects/:id/keys",
		"/console/api/call-records/req_01HZY4V7CQ3G8K5N2M9T1R6S5B":  "/console/api/call-records/:id",
		"/ops/api/models/mdl_01HZY4V7CQ3G8K5N2M9T1R6S5B/prices":     "/ops/api/models/:id/prices",
		"/invite/AbCdEf1234567890123456789012345678901234":          "/invite/:id",
		"/console/api/keys/key_01HZY4V7CQ3G8K5N2M9T1R6S5B":          "/console/api/keys/:id",
		"/console/api/projects/12345":                               "/console/api/projects/:id",
		"/":                                                         "/",
	}
	for in, want := range cases {
		if got := obslog.RouteLabel(in); got != want {
			t.Errorf("RouteLabel(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMiddleware_PanicStillEmitsSummary(t *testing.T) {
	buf := captureLogs(t)
	mw := obslog.Middleware("gateway")
	h := mw(func(http.ResponseWriter, *http.Request) { panic("boom") })
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("panic was swallowed")
			}
		}()
		h(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	}()
	entries := buf.entries(t)
	if len(entries) == 0 || entries[0]["http_status"] != float64(500) {
		t.Fatalf("panic summary = %v", entries)
	}
}

func TestDisableNativeRequestLogging(t *testing.T) {
	rc := rest.RestConf{}
	rc.Middlewares.Log = true
	rc.Middlewares.Trace = true
	obslog.DisableNativeRequestLogging(&rc)
	if rc.Middlewares.Log || rc.Middlewares.Trace || !rc.Telemetry.Disabled {
		t.Fatalf("native request logging not disabled: %+v telemetry=%+v", rc.Middlewares, rc.Telemetry)
	}
	obslog.DisableNativeRequestLogging(nil) // nil-safe
}

func TestSettersAndStreamHelpersAndOptions(t *testing.T) {
	ctx, f := obslog.WithFields(context.Background())
	obslog.SetOrg(ctx, "org_2")
	obslog.SetStream(ctx)
	obslog.MarkStreamInterrupted(ctx)
	obslog.SetTTFT(ctx, 12)
	snap := f.Snapshot()
	if snap[obslog.FieldOrgID] != "org_2" {
		t.Errorf("snapshot = %v", snap)
	}
	if obslog.FieldsFromContext(context.Background()) != nil {
		t.Error("FieldsFromContext(empty) should be nil")
	}
	if got := obslog.TrimPath("/x"); got != "/x" {
		t.Errorf("TrimPath(/x) = %q", got)
	}
	if got := obslog.TrimPath("x"); got != "/x" {
		t.Errorf("TrimPath(x) = %q", got)
	}
	// WithIgnorePath suppresses the summary log for that path.
	buf := captureLogs(t)
	mw := obslog.Middleware("svc", obslog.WithIgnorePath("/healthz"))
	h := mw(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	h(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if buf.raw() != "" {
		t.Errorf("ignored path was logged: %s", buf.raw())
	}
	// Stream fields appear in the on-finish summary.
	var got obslog.Summary
	mw2 := obslog.Middleware("svc", obslog.WithOnFinish(func(s obslog.Summary) { got = s }))
	h2 := mw2(func(w http.ResponseWriter, r *http.Request) {
		obslog.SetStream(r.Context())
		obslog.MarkStreamInterrupted(r.Context())
		obslog.SetTTFT(r.Context(), 5)
		w.WriteHeader(http.StatusOK)
	})
	h2(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/v1/chat/completions", nil))
	if !got.HasStream || !got.StreamInterrupted || !got.HasTTFT || got.TTFTMs != 5 {
		t.Errorf("summary stream fields = %+v", got)
	}
	// ScrubWriter passthrough for Alert/Close/Severe/Stack/Stat/Debug/Slow.
	sw := obslog.NewScrubWriter(logx.NewWriter(buf))
	sw.Debug("d")
	sw.Severe("s")
	sw.Stack("st")
	sw.Stat("stat")
	sw.Alert("a")
	if err := sw.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
}

func TestRouteLabelFor_UsesPathVars(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/console/api/projects/prj_01HZY4V7CQ3G8K5N2M9T1R6S5B/keys", nil)
	req = pathvar.WithVars(req, map[string]string{"id": "prj_01HZY4V7CQ3G8K5N2M9T1R6S5B"})
	if got := obslog.RouteLabelFor(req); got != "/console/api/projects/:id/keys" {
		t.Errorf("RouteLabelFor = %q", got)
	}
	if got := obslog.RouteLabelFor(nil); got != "/" {
		t.Errorf("RouteLabelFor(nil) = %q", got)
	}
}
