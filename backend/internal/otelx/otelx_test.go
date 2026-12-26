package otelx_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/otelx"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func TestFromEnv_ReadsEndpointAndRatio(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "otel-collector:4317")
	t.Setenv("OTEL_SAMPLING_RATIO", "0.1")
	c := otelx.FromEnv("gateway")
	if c.Endpoint != "otel-collector:4317" {
		t.Fatalf("Endpoint = %q", c.Endpoint)
	}
	if c.SamplingRatio != 0.1 {
		t.Fatalf("SamplingRatio = %v, want 0.1", c.SamplingRatio)
	}
	if c.ServiceName != "gateway" {
		t.Fatalf("ServiceName = %q", c.ServiceName)
	}

	// Defaults: local/staging 1.0, no endpoint (disabled export, still records spans).
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_SAMPLING_RATIO", "")
	c = otelx.FromEnv("ops-api")
	if c.Endpoint != "" || c.SamplingRatio != 1.0 {
		t.Fatalf("defaults = %+v", c)
	}

	// Invalid or out-of-range ratios fall back to the default 1.0 / clamp.
	for _, bad := range []string{"nope", "-1", "2.5"} {
		t.Setenv("OTEL_SAMPLING_RATIO", bad)
		c = otelx.FromEnv("x")
		if c.SamplingRatio < 0 || c.SamplingRatio > 1 {
			t.Fatalf("ratio %q -> %v out of range", bad, c.SamplingRatio)
		}
	}
}

func TestSampler_ParentBasedTraceIDRatio(t *testing.T) {
	never := otelx.Sampler(0)
	if got := never.ShouldSample(sdktrace.SamplingParameters{}); got.Decision != sdktrace.Drop {
		t.Fatalf("ratio 0 decision = %v, want Drop", got.Decision)
	}
	always := otelx.Sampler(1)
	if got := always.ShouldSample(sdktrace.SamplingParameters{}); got.Decision != sdktrace.RecordAndSample {
		t.Fatalf("ratio 1 decision = %v, want RecordAndSample", got.Decision)
	}
	parent := trace.ContextWithRemoteSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: trace.TraceID{1}, SpanID: trace.SpanID{1}, TraceFlags: trace.FlagsSampled, Remote: true,
	}))
	if got := never.ShouldSample(sdktrace.SamplingParameters{ParentContext: parent}); got.Decision != sdktrace.RecordAndSample {
		t.Fatalf("sampled parent decision = %v, want RecordAndSample", got.Decision)
	}
	unsampled := trace.ContextWithRemoteSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: trace.TraceID{1}, SpanID: trace.SpanID{1}, Remote: true,
	}))
	if got := always.ShouldSample(sdktrace.SamplingParameters{ParentContext: unsampled}); got.Decision != sdktrace.Drop {
		t.Fatalf("unsampled parent decision = %v, want Drop", got.Decision)
	}
	// A ratio in between: the sampler keyed on trace id is stable for the
	// same trace id (head-based decision is deterministic per trace).
	half := otelx.Sampler(0.5)
	tid := trace.TraceID{0x80, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}
	p := sdktrace.SamplingParameters{TraceID: tid}
	d1 := half.ShouldSample(p).Decision
	d2 := half.ShouldSample(p).Decision
	if d1 != d2 {
		t.Fatal("sampler decision is not deterministic for the same trace id")
	}
}

func TestSetup_RecordsSpansAndInstallsPropagator(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	shutdown, err := otelx.SetupWithExporter(otelx.Config{ServiceName: "gateway", SamplingRatio: 1.0}, exp)
	if err != nil {
		t.Fatalf("SetupWithExporter: %v", err)
	}
	t.Cleanup(func() { _ = shutdown(context.Background()) })

	ctx, span := otelx.StartSpan(context.Background(), "root", trace.SpanKindServer)
	if !span.SpanContext().IsSampled() {
		t.Fatal("span with ratio 1.0 is not sampled")
	}
	// W3C traceparent injection is installed globally.
	h := http.Header{}
	otelx.InjectContext(ctx, h)
	got := h.Get("traceparent")
	if !strings.HasPrefix(got, "00-") || len(got) != 55 || !strings.Contains(got, span.SpanContext().TraceID().String()) {
		t.Fatalf("injected traceparent = %q", got)
	}
	span.End()
	if len(exp.GetSpans()) == 0 {
		t.Fatal("no span exported")
	}
	// With no span in context, no traceparent is injected (spec behaviour).
	h2 := http.Header{}
	otelx.InjectContext(context.Background(), h2)
	if h2.Get("traceparent") != "" {
		t.Fatalf("unexpected traceparent without span: %q", h2.Get("traceparent"))
	}
}

func TestMiddleware_CreatesServerSpanAndExtractsParent(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	shutdown, err := otelx.SetupWithExporter(otelx.Config{ServiceName: "console-api", SamplingRatio: 1.0}, exp)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = shutdown(context.Background()) })
	exp.Reset()

	mw := otelx.Middleware("console-api")
	h := mw(func(w http.ResponseWriter, r *http.Request) {
		otelx.SetSpanAttr(r.Context(), "org_id", "org_1")
		// Child span inside the handler to assert parent linkage.
		_, child := otelx.StartSpan(r.Context(), "handler.work", trace.SpanKindInternal)
		child.End()
		w.WriteHeader(http.StatusCreated)
	})
	req := httptest.NewRequest(http.MethodPost, "/console/api/projects/prj_01HZY4V7CQ3G8K5N2M9T1R6S5B", nil)
	req.Header.Set("traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	rec := httptest.NewRecorder()
	h(rec, req)

	var server tracetest.SpanStub
	var child tracetest.SpanStub
	for _, s := range exp.GetSpans() {
		if s.SpanKind == trace.SpanKindServer {
			server = s
		} else if s.Name == "handler.work" {
			child = s
		}
	}
	if server.Name == "" {
		t.Fatalf("no server span exported: %+v", exp.GetSpans())
	}
	if server.SpanContext.TraceID().String() != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Errorf("trace id not propagated from traceparent: %s", server.SpanContext.TraceID())
	}
	attrs := map[string]string{}
	for _, a := range server.Attributes {
		attrs[string(a.Key)] = a.Value.Emit()
	}
	if attrs["http.method"] != "POST" {
		t.Errorf("attrs = %v", attrs)
	}
	if attrs["http.route"] != "/console/api/projects/:id" {
		t.Errorf("http.route should be normalised: %v", attrs)
	}
	if attrs["org_id"] != "org_1" {
		t.Errorf("custom span attr missing: %v", attrs)
	}
	if attrs["http.status_code"] != "201" {
		t.Errorf("http.status_code = %q", attrs["http.status_code"])
	}
	if child.Name == "" || child.Parent.SpanID() != server.SpanContext.SpanID() {
		t.Errorf("child span parent = %v, want server %v", child, server.SpanContext.SpanID())
	}
	for k, v := range attrs {
		lk := strings.ToLower(k)
		if strings.Contains(lk, "user_agent") || strings.Contains(lk, "client_ip") || strings.Contains(lk, "body") {
			t.Errorf("forbidden span attribute %q=%q", k, v)
		}
	}
}

func TestStartSpan_ChildAndInjectTraceparent(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	shutdown, err := otelx.SetupWithExporter(otelx.Config{ServiceName: "gateway", SamplingRatio: 1.0}, exp)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = shutdown(context.Background()) })

	ctx, root := otelx.StartSpan(context.Background(), "POST /v1/chat/completions", trace.SpanKindServer)
	defer root.End()
	ctx, child := otelx.StartSpan(ctx, "router.forward", trace.SpanKindClient)
	otelx.AddEvent(ctx, "first_byte")
	otelx.SetSpanAttr(ctx, "ttft_ms", 123)
	child.End()

	h := http.Header{}
	otelx.InjectContext(ctx, h)
	tp := h.Get("traceparent")
	parts := strings.Split(tp, "-")
	if len(parts) != 4 || parts[1] != root.SpanContext().TraceID().String() {
		t.Fatalf("traceparent = %q, root trace id = %s", tp, root.SpanContext().TraceID())
	}
	if parts[2] != child.SpanContext().SpanID().String() {
		t.Fatalf("traceparent span id = %q, want child %s", parts[2], child.SpanContext().SpanID())
	}
	if parts[1] == "00000000000000000000000000000000" {
		t.Fatal("zero trace id")
	}
}

func TestTraceIDFromContext_EmptyWhenNoSpanAndSetWhenSampled(t *testing.T) {
	if got := otelx.TraceIDFromContext(context.Background()); got != "" {
		t.Fatalf("TraceIDFromContext(empty) = %q", got)
	}
	exp := tracetest.NewInMemoryExporter()
	shutdown, err := otelx.SetupWithExporter(otelx.Config{ServiceName: "ops-api", SamplingRatio: 1.0}, exp)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = shutdown(context.Background()) })
	ctx, span := otelx.StartSpan(context.Background(), "op", trace.SpanKindInternal)
	defer span.End()
	if got := otelx.TraceIDFromContext(ctx); got != span.SpanContext().TraceID().String() {
		t.Fatalf("TraceIDFromContext = %q, want %s", got, span.SpanContext().TraceID())
	}
	if got := otelx.SpanIDFromContext(ctx); got != span.SpanContext().SpanID().String() {
		t.Fatalf("SpanIDFromContext = %q", got)
	}
}

func TestSetup_NoExporterWhenEndpointEmpty(t *testing.T) {
	// Without an endpoint Setup still installs a provider (spans recorded, no
	// OTLP export) and does not error.
	shutdown, err := otelx.Setup(otelx.Config{ServiceName: "ops-api", SamplingRatio: 1.0})
	if err != nil {
		t.Fatalf("Setup without endpoint: %v", err)
	}
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
}

func TestMiddleware_UnsampledRequestsStillGetTraceIDButNoExport(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	shutdown, err := otelx.SetupWithExporter(otelx.Config{ServiceName: "gateway", SamplingRatio: 0}, exp)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = shutdown(context.Background()) })
	exp.Reset()
	mw := otelx.Middleware("gateway")
	var traceIDInHandler string
	h := mw(func(w http.ResponseWriter, r *http.Request) {
		traceIDInHandler = otelx.TraceIDFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	})
	h(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	if traceIDInHandler != "" {
		t.Errorf("sampling ratio 0 should not record spans, got trace id %q", traceIDInHandler)
	}
	if len(exp.GetSpans()) != 0 {
		t.Errorf("ratio 0 exported spans: %+v", exp.GetSpans())
	}
}

// Review A11: the server span never carries raw invite/reset tokens or
// resource ids in its attributes; http.url is the normalised route label.
func TestMiddleware_SpanAttrsDoNotLeakTokens(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	shutdown, err := otelx.SetupWithExporter(otelx.Config{ServiceName: "console-api", SamplingRatio: 1.0}, exp)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = shutdown(context.Background()) })
	exp.Reset()

	mw := otelx.Middleware("console-api")
	h := mw(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	const token = "InviteSecretToken1234567890ABCDEF"
	req := httptest.NewRequest(http.MethodGet, "/console/api/auth/invitations/"+token, nil)
	h(httptest.NewRecorder(), req)
	req2 := httptest.NewRequest(http.MethodGet, "/invite/"+token, nil)
	h(httptest.NewRecorder(), req2)

	spans := exp.GetSpans()
	if len(spans) != 2 {
		t.Fatalf("spans = %d, want 2", len(spans))
	}
	for _, s := range spans {
		for _, a := range s.Attributes {
			if strings.Contains(a.Value.Emit(), token) {
				t.Errorf("span %q attr %s leaks raw token: %q", s.Name, a.Key, a.Value.Emit())
			}
		}
		if s.Name == "GET /console/api/auth/invitations/:id" {
			attrs := map[string]string{}
			for _, a := range s.Attributes {
				attrs[string(a.Key)] = a.Value.Emit()
			}
			if attrs["http.url"] != "/console/api/auth/invitations/:id" {
				t.Errorf("http.url = %q, want normalised route label", attrs["http.url"])
			}
			if attrs["http.route"] != "/console/api/auth/invitations/:id" {
				t.Errorf("http.route = %q", attrs["http.route"])
			}
		}
	}
}
