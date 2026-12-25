// Package otelx wires OpenTelemetry distributed tracing for the four Go
// services (docs/operations/observability.md §5, ADR-0017):
//
//   - W3C TraceContext propagator (traceparent injection/extraction).
//   - ParentBased(TraceIDRatio) head sampling from OTEL_SAMPLING_RATIO
//     (prod 0.1, staging/local 1.0), configurable per service.
//   - otlpgrpc exporter to OTEL_EXPORTER_OTLP_ENDPOINT (the OTel Collector).
//   - Server-span middleware (one span per request; route-normalised span
//     names so identifiers never leak into span names) and StartSpan/Inject
//     helpers for the gateway's internal span breakdown (auth / quota /
//     router.forward / meter.enqueue) and the usage consumer's
//     consume → db.insert → aggregate spans.
//   - Span attributes are limited to safe values: methods, routes, status
//     codes, tenant ids, model names and timing. Request/response bodies,
//     credentials, IP addresses and User-Agent are never recorded.
//
// trace_id is only for chain timing breakdown; request_id (internal/reqid)
// remains the always-present, unsampled troubleshooting key (ADR-0017).
package otelx

import (
	"context"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/obslog"
	"github.com/poorCode/sass-platform/backend/internal/reqid"
	"github.com/zeromicro/go-zero/core/logx"
	"github.com/zeromicro/go-zero/core/proc"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.4.0"
	"go.opentelemetry.io/otel/trace"
)

// Config configures the tracing pipeline for one service.
type Config struct {
	// ServiceName is the OTel service.name resource attribute.
	ServiceName string
	// Endpoint is the OTLP gRPC collector endpoint (host:port). Empty
	// disables export (spans are still recorded locally).
	Endpoint string
	// SamplingRatio is the head-based sampling ratio in [0, 1] for root
	// spans; parent decisions are respected (ParentBased).
	SamplingRatio float64
}

// FromEnv reads the tracing configuration from the environment
// (OTEL_EXPORTER_OTLP_ENDPOINT, OTEL_SAMPLING_RATIO; defaults: empty endpoint
// and 1.0 ratio).
func FromEnv(service string) Config {
	c := Config{
		ServiceName:   service,
		Endpoint:      strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT")),
		SamplingRatio: 1.0,
	}
	if raw := strings.TrimSpace(os.Getenv("OTEL_SAMPLING_RATIO")); raw != "" {
		if v, err := strconv.ParseFloat(raw, 64); err == nil {
			if v < 0 {
				v = 0
			}
			if v > 1 {
				v = 1
			}
			c.SamplingRatio = v
		}
	}
	return c
}

// Sampler returns the platform sampler: ParentBased(TraceIDRatio).
func Sampler(ratio float64) sdktrace.Sampler {
	if ratio < 0 {
		ratio = 0
	}
	if ratio > 1 {
		ratio = 1
	}
	return sdktrace.ParentBased(sdktrace.TraceIDRatioBased(ratio))
}

var (
	setupMu     sync.Mutex
	currentTP   *sdktrace.TracerProvider
	configured  atomic.Bool
	installOnce sync.Once
)

// Setup initialises the global TracerProvider and W3C propagator. When
// Endpoint is set, an otlpgrpc exporter (insecure, collector in-cluster) is
// attached with a batcher. The returned shutdown function flushes and stops
// the provider; register it as a go-zero process shutdown listener (see
// InstallShutdownHook).
// SetupWithExporter is Setup with an explicit synchronous SpanExporter (tests
// and custom exporters).
func SetupWithExporter(cfg Config, exp sdktrace.SpanExporter) (func(context.Context) error, error) {
	cfg.Endpoint = "in-memory"
	return setup(cfg, func(context.Context, string) (sdktrace.SpanExporter, error) { return exp, nil }, true)
}

func Setup(cfg Config) (func(context.Context) error, error) {
	factory := func(ctx context.Context, endpoint string) (sdktrace.SpanExporter, error) {
		opts := []otlptracegrpc.Option{otlptracegrpc.WithInsecure(), otlptracegrpc.WithEndpoint(endpoint)}
		return otlptracegrpc.New(ctx, opts...)
	}
	return setup(cfg, factory, false)
}

func setupWithFactory(cfg Config, factory func(context.Context, string) (sdktrace.SpanExporter, error)) (func(context.Context) error, error) {
	return setup(cfg, factory, false)
}

func setup(cfg Config, factory func(context.Context, string) (sdktrace.SpanExporter, error), syncExport bool) (func(context.Context) error, error) {
	if cfg.ServiceName == "" {
		cfg.ServiceName = "sass-platform"
	}
	res := resource.NewSchemaless(
		semconv.ServiceNameKey.String(cfg.ServiceName),
		semconv.TelemetrySDKLanguageGo,
	)
	opts := []sdktrace.TracerProviderOption{
		sdktrace.WithSampler(Sampler(cfg.SamplingRatio)),
		sdktrace.WithResource(res),
	}
	if cfg.Endpoint != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		exp, err := factory(ctx, cfg.Endpoint)
		if err != nil {
			return nil, err
		}
		if syncExport {
			opts = append(opts, sdktrace.WithSyncer(exp))
		} else {
			opts = append(opts, sdktrace.WithBatcher(exp))
		}
	}
	tp := sdktrace.NewTracerProvider(opts...)
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{}, propagation.Baggage{},
	))
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
		logx.WithContext(context.Background()).Errorf("[otel] %v", err)
	}))
	setupMu.Lock()
	prev := currentTP
	currentTP = tp
	setupMu.Unlock()
	configured.Store(true)
	shutdown := func(ctx context.Context) error {
		setupMu.Lock()
		if currentTP == tp {
			currentTP = prev
			if prev != nil {
				otel.SetTracerProvider(prev)
			} else {
				otel.SetTracerProvider(trace.NewNoopTracerProvider())
			}
		}
		setupMu.Unlock()
		return tp.Shutdown(ctx)
	}
	return shutdown, nil
}

// InstallShutdownHook registers the shutdown function with the go-zero proc
// shutdown listener list so buffered spans are flushed on graceful stop.
func InstallShutdownHook(shutdown func(context.Context) error) {
	if shutdown == nil {
		return
	}
	proc.AddShutdownListener(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = shutdown(ctx)
	})
}

// InstallFromEnv is the standard startup helper for each service main/server:
// reads env, calls Setup (skipping when no endpoint is configured — spans are
// still recorded locally with the configured sampler, but nothing is
// exported), installs the shutdown hook, and returns the config.
//
// A startup error (e.g. unreachable exporter at construction time) is logged
// and does not fail the service: tracing is optional and must never prevent
// serving traffic.
func InstallFromEnv(service string) Config {
	cfg := FromEnv(service)
	if configured.Load() {
		return cfg
	}
	installOnce.Do(func() {
		if configured.Load() {
			return
		}
		shutdown, err := Setup(cfg)
		if err != nil {
			logx.Errorf("otelx: setup for %s failed (tracing disabled): %v", service, err)
			return
		}
		InstallShutdownHook(shutdown)
	})
	return cfg
}

// Inject adds the W3C traceparent header for ctx's current span into h.
func Inject(ctx context.Context, h http.Header) {
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(h))
}

// InjectContext is an alias of Inject for call sites that make the context
// explicit.
func InjectContext(ctx context.Context, h http.Header) { Inject(ctx, h) }

// Extract returns a context with the incoming W3C trace context from h.
func Extract(ctx context.Context, h http.Header) context.Context {
	return otel.GetTextMapPropagator().Extract(ctx, propagation.HeaderCarrier(h))
}

// ExtractTraceparent returns a context carrying the trace context parsed
// from a raw traceparent header value ("" returns ctx unchanged).
func ExtractTraceparent(ctx context.Context, traceparent string) context.Context {
	if traceparent == "" {
		return ctx
	}
	h := http.Header{}
	h.Set("traceparent", traceparent)
	return Extract(ctx, h)
}

// NewTraceparent builds a valid W3C traceparent for a parent-less outgoing
// request when no span context is available (fallback used by callers outside
// an instrumented path).
func NewTraceparent() string {
	h := http.Header{}
	Inject(context.Background(), h)
	return h.Get("traceparent")
}

// Tracer returns the platform tracer from the global provider.
func Tracer() trace.Tracer {
	return otel.Tracer("github.com/poorCode/sass-platform/backend")
}

// StartSpan starts a span named name from ctx (child of ctx's span, or a new
// root). The returned context carries the span; callers must End the span.
func StartSpan(ctx context.Context, name string, kind trace.SpanKind, attrs ...attribute.KeyValue) (context.Context, trace.Span) {
	if ctx == nil {
		ctx = context.Background()
	}
	opts := []trace.SpanStartOption{trace.WithSpanKind(kind)}
	if len(attrs) > 0 {
		opts = append(opts, trace.WithAttributes(attrs...))
	}
	return Tracer().Start(ctx, name, opts...)
}

// SetSpanAttr sets an attribute on ctx's current span (no-op without a span).
func SetSpanAttr(ctx context.Context, key string, value any) {
	span := trace.SpanFromContext(ctx)
	if !span.IsRecording() {
		return
	}
	span.SetAttributes(Attr(key, value))
}

// AddEvent records a named event on ctx's current span.
func AddEvent(ctx context.Context, name string, attrs ...attribute.KeyValue) {
	span := trace.SpanFromContext(ctx)
	if !span.IsRecording() {
		return
	}
	span.AddEvent(name, trace.WithAttributes(attrs...))
}

// RecordError marks ctx's current span failed and records the error message.
// Callers must pass an already-scrubbed message: span attributes never carry
// credentials or body content.
func RecordError(ctx context.Context, err error) {
	if err == nil {
		return
	}
	span := trace.SpanFromContext(ctx)
	if !span.IsRecording() {
		return
	}
	span.RecordError(err, trace.WithStackTrace(false))
	span.SetStatus(codes.Error, "error")
}

// MarkFailed sets the span status to error with a short reason (no details).
func MarkFailed(ctx context.Context, reason string) {
	span := trace.SpanFromContext(ctx)
	if span.IsRecording() {
		span.SetStatus(codes.Error, reason)
	}
}

// TraceIDFromContext returns the current sampled span's trace id, or "" when
// the request was not sampled (unsampled requests have no trace to look up).
func TraceIDFromContext(ctx context.Context) string {
	sc := trace.SpanContextFromContext(ctx)
	if !sc.HasTraceID() || !sc.IsSampled() {
		return ""
	}
	return sc.TraceID().String()
}

// SpanIDFromContext returns the current span's span id, or "".
func SpanIDFromContext(ctx context.Context) string {
	sc := trace.SpanContextFromContext(ctx)
	if !sc.HasSpanID() {
		return ""
	}
	return sc.SpanID().String()
}

// Attr builds a typed attribute value from a Go value.
func Attr(key string, value any) attribute.KeyValue {
	switch v := value.(type) {
	case string:
		return attribute.String(key, v)
	case int:
		return attribute.Int(key, v)
	case int64:
		return attribute.Int64(key, v)
	case bool:
		return attribute.Bool(key, v)
	case float64:
		return attribute.Float64(key, v)
	default:
		return attribute.String(key, "")
	}
}

// SpanFromContext returns ctx's current span or nil when there is none.
func SpanFromContext(ctx context.Context) trace.Span {
	if ctx == nil {
		return nil
	}
	span := trace.SpanFromContext(ctx)
	if span.SpanContext().IsValid() {
		return span
	}
	return nil
}

// Middleware returns a go-zero rest.Middleware that extracts incoming W3C
// trace context, starts the server span for the request and ends it with the
// response status recorded. Span name = "<METHOD> <route label>"; the route
// label collapses IDs to :id so no token/ULID ever appears in a span name.
func Middleware(service string) func(http.HandlerFunc) http.HandlerFunc {
	return func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			ctx := Extract(r.Context(), r.Header)
			route := obslog.RouteLabelFor(r)
			spanName := r.Method + " " + route
			ctx, span := Tracer().Start(ctx, spanName,
				trace.WithSpanKind(trace.SpanKindServer),
				trace.WithAttributes(
					semconv.HTTPMethodKey.String(r.Method),
					semconv.HTTPRouteKey.String(route),
					semconv.HTTPURLKey.String(r.URL.Path),
					attribute.String("service.name", service),
				),
			)
			if rid := reqid.FromContext(ctx); rid != "" {
				span.SetAttributes(attribute.String("request_id", rid))
			}
			defer func() {
				if rec := recover(); rec != nil {
					span.SetStatus(codes.Error, "panic")
					span.End()
					panic(rec)
				}
				span.End()
			}()
			// The (possibly unsampled) span context stays in ctx so logx can
			// correlate trace_id and the gateway forwards a W3C traceparent
			// (with the sampled flag 00 when not sampled).
			rec := &statusWriter{ResponseWriter: w}
			next(rec, r.WithContext(ctx))
			code := rec.status
			if code == 0 {
				code = http.StatusOK
			}
			span.SetAttributes(semconv.HTTPStatusCodeKey.Int(code))
			if code >= 500 {
				span.SetStatus(codes.Error, http.StatusText(code))
			}
		}
	}
}

// WrapHandler wraps an http.Handler (e.g. the 404/405 handlers that go-zero
// dispatches outside the middleware chain) with the tracing server span.
func WrapHandler(service string, next http.Handler) http.Handler {
	mw := Middleware(service)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mw(next.ServeHTTP)(w, r)
	})
}

// statusWriter captures the response status and forwards Flush.
type statusWriter struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (s *statusWriter) WriteHeader(code int) {
	if !s.wrote {
		s.status = code
		s.wrote = true
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusWriter) Write(b []byte) (int, error) {
	if !s.wrote {
		s.status = http.StatusOK
		s.wrote = true
	}
	return s.ResponseWriter.Write(b)
}

func (s *statusWriter) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap exposes the underlying writer.
func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// TraceparentFromContext builds the W3C traceparent header value for ctx's
// current span ("" when ctx carries no recording span).
func TraceparentFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	h := http.Header{}
	InjectContext(ctx, h)
	return h.Get("traceparent")
}

// RequestIDAttr returns a middleware that copies the request_id from ctx onto
// the active server span (run after the request-ID middleware).
func RequestIDAttr() func(http.HandlerFunc) http.HandlerFunc {
	return func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if rid := reqid.FromContext(r.Context()); rid != "" {
				SetSpanAttr(r.Context(), "request_id", rid)
			}
			next(w, r)
		}
	}
}

// SetTenantAttrs records the tenant identity attributes on ctx's current span.
func SetTenantAttrs(ctx context.Context, orgID, projectID, apiKeyID string) {
	span := trace.SpanFromContext(ctx)
	if !span.IsRecording() {
		return
	}
	attrs := make([]attribute.KeyValue, 0, 3)
	if orgID != "" {
		attrs = append(attrs, attribute.String("org_id", orgID))
	}
	if projectID != "" {
		attrs = append(attrs, attribute.String("project_id", projectID))
	}
	if apiKeyID != "" {
		attrs = append(attrs, attribute.String("api_key_id", apiKeyID))
	}
	if len(attrs) > 0 {
		span.SetAttributes(attrs...)
	}
}
