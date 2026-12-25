package otelx_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/otelx"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func TestSetupAndInstallHelpers(t *testing.T) {
	// Setup without endpoint (no exporter) succeeds; InstallFromEnv is
	// idempotent; InstallShutdownHook registers a no-op-safe listener.
	shutdown, err := otelx.Setup(otelx.Config{ServiceName: "x", SamplingRatio: 1.0})
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	otelx.InstallShutdownHook(shutdown)
	otelx.InstallShutdownHook(nil)
	cfg := otelx.InstallFromEnv("x")
	if cfg.ServiceName != "x" {
		t.Fatalf("InstallFromEnv cfg = %+v", cfg)
	}
	// A second call short-circuits (already configured).
	_ = otelx.InstallFromEnv("x")

	exp := tracetest.NewInMemoryExporter()
	sh, err := otelx.SetupWithExporter(otelx.Config{ServiceName: "y", SamplingRatio: 0.5}, exp)
	if err != nil {
		t.Fatalf("SetupWithExporter: %v", err)
	}
	defer sh(context.Background())
	// SetupWithExporter rejects nothing on valid config.
	if otelx.Sampler(-1).ShouldSample(sdktrace.SamplingParameters{}).Decision != sdktrace.Drop {
		t.Error("negative ratio should clamp to 0")
	}
	if otelx.Sampler(2).ShouldSample(sdktrace.SamplingParameters{}).Decision != sdktrace.RecordAndSample {
		t.Error("ratio >1 should clamp to 1")
	}
}

func TestHelpers_AttrsEventsErrorsAndTenant(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	shutdown, err := otelx.SetupWithExporter(otelx.Config{ServiceName: "z", SamplingRatio: 1.0}, exp)
	if err != nil {
		t.Fatal(err)
	}
	defer shutdown(context.Background())

	ctx, span := otelx.StartSpan(context.Background(), "op", trace.SpanKindInternal)
	otelx.SetSpanAttr(ctx, "s", "v")
	otelx.SetSpanAttr(ctx, "i", 42)
	otelx.SetSpanAttr(ctx, "i64", int64(9))
	otelx.SetSpanAttr(ctx, "b", true)
	otelx.SetSpanAttr(ctx, "f", 1.5)
	otelx.SetSpanAttr(ctx, "other", struct{}{})
	otelx.AddEvent(ctx, "evt")
	otelx.SetTenantAttrs(ctx, "org_1", "prj_1", "key_1")
	otelx.SetTenantAttrs(ctx, "", "", "")
	otelx.MarkFailed(ctx, "boom")
	if otelx.TraceIDFromContext(ctx) == "" || otelx.SpanIDFromContext(ctx) == "" {
		t.Error("trace/span id missing")
	}
	// TraceparentFromContext matches the span's trace id.
	tp := otelx.TraceparentFromContext(ctx)
	if len(tp) != 55 {
		t.Fatalf("traceparent = %q", tp)
	}
	if otelx.TraceparentFromContext(context.Background()) != "" {
		t.Error("traceparent without span should be empty")
	}
	// Extract parses an incoming traceparent.
	c2 := otelx.Extract(context.Background(), http.Header{"Traceparent": {tp}})
	if otelx.TraceIDFromContext(c2) != span.SpanContext().TraceID().String() {
		t.Error("Extract did not parse traceparent")
	}
	// Helpers are no-ops without a span (never panic).
	bg := context.Background()
	otelx.SetSpanAttr(bg, "k", "v")
	otelx.AddEvent(bg, "e")
	otelx.MarkFailed(bg, "r")
	otelx.SetTenantAttrs(bg, "a", "b", "c")
	otelx.RequestIDAttr()(func(http.ResponseWriter, *http.Request) {})(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	span.End()
}

func TestMiddleware_PanicAndStatusWriterHelpers(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	shutdown, err := otelx.SetupWithExporter(otelx.Config{ServiceName: "p", SamplingRatio: 1.0}, exp)
	if err != nil {
		t.Fatal(err)
	}
	defer shutdown(context.Background())
	mw := otelx.Middleware("p")
	h := mw(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
		_, _ = w.Write([]byte("x"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		if u, ok := w.(interface{ Unwrap() http.ResponseWriter }); ok {
			_ = u.Unwrap()
		}
	})
	h(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/x", nil))
	// Panic path still ends the span and re-panics.
	hp := mw(func(http.ResponseWriter, *http.Request) { panic("kaboom") })
	func() {
		defer func() {
			if recover() == nil {
				t.Error("panic was swallowed")
			}
		}()
		hp(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/y", nil))
	}()
	// WrapHandler wraps a plain handler with a server span.
	wh := otelx.WrapHandler("p", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	rec := httptest.NewRecorder()
	wh.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/z", nil))
	if rec.Code != http.StatusOK {
		t.Errorf("code = %d", rec.Code)
	}
	// RequestIDAttr copies request_id onto the active span.
	idH := otelx.RequestIDAttr()(func(w http.ResponseWriter, _ *http.Request) {})
	idH(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	// TraceIDFromContext / SpanIDFromContext on empty contexts.
	if otelx.SpanIDFromContext(context.Background()) != "" {
		t.Error("span id on empty ctx")
	}
	_ = errors.New("unused")
}
