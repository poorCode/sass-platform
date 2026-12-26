// Package obslog implements the unified structured-logging conventions of
// docs/operations/observability.md §2 for all four Go services:
//
//   - JSON logx output with the standard field keys ts / level / service /
//     msg / trace_id / span_id (ApplyLogConf).
//   - Exactly one info summary log per HTTP request, emitted by Middleware
//     when the request completes, carrying request_id, org_id, project_id,
//     api_key_id (when known), model, endpoint, http_status, error_code and
//     latency_ms (plus ttft_ms for streams).
//   - Failed requests add an error log with the scrubbed internal error
//     detail.
//   - Request bodies, SSE frames, credentials and client IP/UA are never
//     logged; every field value passes through redact.Scrub and the installed
//     Writer scrubs every log line as a last line of defence.
//
// The request-scoped state lives in the request context (see WithFields /
// Set*); handlers and middlewares fill tenant and request fields via the
// setters, and apperror records the error code on the same state.
package obslog

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/redact"
	"github.com/poorCode/sass-platform/backend/internal/reqid"
	"github.com/zeromicro/go-zero/core/logx"
	"github.com/zeromicro/go-zero/rest"
)

// Service names used for the `service` log field.
const (
	ServiceGateway    = "gateway"
	ServiceConsoleAPI = "console-api"
	ServiceUsage      = "usage"
	ServiceOpsAPI     = "ops-api"
)

// Log field names (docs/operations/observability.md §2).
const (
	FieldService    = "service"
	FieldRequestID  = "request_id"
	FieldOrgID      = "org_id"
	FieldProjectID  = "project_id"
	FieldAPIKeyID   = "api_key_id"
	FieldModel      = "model"
	FieldEndpoint   = "endpoint"
	FieldHTTPStatus = "http_status"
	FieldErrorCode  = "error_code"
	FieldLatencyMs  = "latency_ms"
	FieldTTFTMs     = "ttft_ms"
)

// SummaryMessage is the msg of the one-per-request info summary log.
const SummaryMessage = "request completed"

// ApplyLogConf mutates conf into the unified logging configuration: JSON
// encoding, default console mode and info level, and the field keys required
// by docs/operations/observability.md §2 (ts, msg, trace_id, span_id).
func ApplyLogConf(conf *logx.LogConf, service string) {
	if conf == nil {
		return
	}
	conf.Encoding = "json"
	if conf.Mode == "" {
		conf.Mode = "console"
	}
	if conf.Level == "" {
		conf.Level = "info"
	}
	if conf.ServiceName == "" {
		conf.ServiceName = service
	}
	conf.FieldKeys.TimestampKey = "ts"
	conf.FieldKeys.ContentKey = "msg"
	conf.FieldKeys.TraceKey = "trace_id"
	conf.FieldKeys.SpanKey = "span_id"
	conf.FieldKeys.LevelKey = "level"
	conf.FieldKeys.CallerKey = "caller"
	conf.FieldKeys.DurationKey = "duration"
}

// DisableNativeRequestLogging turns off go-zero's built-in http trace/log
// middlewares and its own OTel telemetry agent: internal/otelx provides the
// server span and internal/obslog provides the one-per-request JSON summary.
// go-zero's native LogHandler logs non-JSON lines and dumps request bodies on
// 5xx, which violates docs/operations/observability.md §2.
func DisableNativeRequestLogging(restConf *rest.RestConf) {
	if restConf == nil {
		return
	}
	restConf.Middlewares.Log = false
	restConf.Middlewares.Trace = false
	restConf.Telemetry.Disabled = true
}

// AddServiceFields adds the `service` global field once per process per
// service name. Call at server startup after logx is configured; safe to
// call repeatedly.
func AddServiceFields(service string) {
	if service == "" {
		return
	}
	seen.Lock()
	defer seen.Unlock()
	if seen.names[service] {
		return
	}
	seen.names[service] = true
	logx.AddGlobalFields(logx.Field(FieldService, service))
}

var seen = struct {
	sync.Mutex
	names map[string]bool
}{names: map[string]bool{}}

// InstallWriter swaps go-zero's console writer (which splits stdout/stderr
// and colours output) for a JSON stdout writer that scrubs every log line
// through redact.Scrub as a final defence. Call after rest.MustNewServer (and
// its SetUp) has configured logx.
func InstallWriter() {
	logx.SetWriter(NewScrubWriter(logx.NewWriter(os.Stdout)))
}

// ---------------------------------------------------------------------------
// Scrubbing writer
// ---------------------------------------------------------------------------

// ScrubWriter wraps a logx.Writer and scrubs every message and string field
// value with redact.Scrub before delegating. Values implementing
// logx.Sensitive are masked instead of scrubbed.
type ScrubWriter struct {
	inner logx.Writer
}

// NewScrubWriter wraps inner with redact.Scrub.
func NewScrubWriter(inner logx.Writer) *ScrubWriter {
	return &ScrubWriter{inner: inner}
}

func scrubAny(v any) any {
	if s, ok := v.(logx.Sensitive); ok {
		return s.MaskSensitive()
	}
	switch val := v.(type) {
	case nil:
		return nil
	case string:
		return redact.Scrub(val)
	case error:
		return redact.Scrub(val.Error())
	case fmt.Stringer:
		return redact.Scrub(val.String())
	default:
		return v
	}
}

func scrubFields(fields []logx.LogField) []logx.LogField {
	if len(fields) == 0 {
		return fields
	}
	out := make([]logx.LogField, len(fields))
	for i, f := range fields {
		out[i] = logx.Field(f.Key, scrubAny(f.Value))
	}
	return out
}

func (w *ScrubWriter) Alert(v any) { w.inner.Alert(scrubAny(v)) }

func (w *ScrubWriter) Close() error { return w.inner.Close() }

func (w *ScrubWriter) Debug(v any, fields ...logx.LogField) {
	w.inner.Debug(scrubAny(v), scrubFields(fields)...)
}

func (w *ScrubWriter) Error(v any, fields ...logx.LogField) {
	w.inner.Error(scrubAny(v), scrubFields(fields)...)
}

func (w *ScrubWriter) Info(v any, fields ...logx.LogField) {
	w.inner.Info(scrubAny(v), scrubFields(fields)...)
}

func (w *ScrubWriter) Severe(v any) { w.inner.Severe(scrubAny(v)) }

func (w *ScrubWriter) Slow(v any, fields ...logx.LogField) {
	w.inner.Slow(scrubAny(v), scrubFields(fields)...)
}

func (w *ScrubWriter) Stack(v any) { w.inner.Stack(scrubAny(v)) }

func (w *ScrubWriter) Stat(v any, fields ...logx.LogField) {
	w.inner.Stat(scrubAny(v), scrubFields(fields)...)
}

// ---------------------------------------------------------------------------
// Per-request state
// ---------------------------------------------------------------------------

type stateKey struct{}

// Fields is the per-request structured-log state stored in the request
// context. Setters mutate it; the middleware snapshots it when emitting the
// summary log.
type Fields struct {
	mu                sync.Mutex
	orgID             string
	projectID         string
	apiKeyID          string
	model             string
	endpoint          string
	errorCode         string
	ttftMs            int
	hasTTFT           bool
	stream            bool
	streamInterrupted bool
	internalErr       error
	extra             map[string]string
}

// WithFields returns a context carrying a fresh request-scoped log state and
// the Fields handle to it.
func WithFields(ctx context.Context) (context.Context, *Fields) {
	f := &Fields{}
	return context.WithValue(ctx, stateKey{}, f), f
}

// FieldsFromContext returns the request log state stored in ctx, or nil.
func FieldsFromContext(ctx context.Context) *Fields {
	if ctx == nil {
		return nil
	}
	f, _ := ctx.Value(stateKey{}).(*Fields)
	return f
}

func mutate(ctx context.Context, fn func(*Fields)) {
	if f := FieldsFromContext(ctx); f != nil {
		f.mu.Lock()
		fn(f)
		f.mu.Unlock()
	}
}

// Snapshot returns a copy of the string fields currently recorded.
func (f *Fields) Snapshot() map[string]string {
	out := map[string]string{}
	if f == nil {
		return out
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.orgID != "" {
		out[FieldOrgID] = f.orgID
	}
	if f.projectID != "" {
		out[FieldProjectID] = f.projectID
	}
	if f.apiKeyID != "" {
		out[FieldAPIKeyID] = f.apiKeyID
	}
	if f.model != "" {
		out[FieldModel] = f.model
	}
	if f.endpoint != "" {
		out[FieldEndpoint] = f.endpoint
	}
	if f.errorCode != "" {
		out[FieldErrorCode] = f.errorCode
	}
	for k, v := range f.extra {
		out[k] = v
	}
	return out
}

// SetTenant records the tenant identity fields on the request log context.
func SetTenant(ctx context.Context, orgID, projectID, apiKeyID string) {
	mutate(ctx, func(f *Fields) {
		if orgID != "" {
			f.orgID = orgID
		}
		if projectID != "" {
			f.projectID = projectID
		}
		if apiKeyID != "" {
			f.apiKeyID = apiKeyID
		}
	})
}

// SetOrg records only the organization ID.
func SetOrg(ctx context.Context, orgID string) { SetTenant(ctx, orgID, "", "") }

// SetModel records the requested model name.
func SetModel(ctx context.Context, model string) {
	mutate(ctx, func(f *Fields) { f.model = model })
}

// SetEndpoint overrides the logged endpoint (defaults to the request path).
func SetEndpoint(ctx context.Context, endpoint string) {
	mutate(ctx, func(f *Fields) { f.endpoint = endpoint })
}

// SetErrorCode records the platform error code for the summary log.
func SetErrorCode(ctx context.Context, code string) {
	mutate(ctx, func(f *Fields) { f.errorCode = code })
}

// SetTTFT records the time-to-first-token for streaming requests.
func SetTTFT(ctx context.Context, ms int) {
	mutate(ctx, func(f *Fields) {
		f.ttftMs = ms
		f.hasTTFT = true
	})
}

// SetStream marks the request as a streaming (SSE) response (metrics: stream
// count).
func SetStream(ctx context.Context) {
	mutate(ctx, func(f *Fields) { f.stream = true })
}

// MarkStreamInterrupted marks a streaming request as interrupted (client
// disconnect or upstream failure mid-stream) for the stream interruption
// metric.
func MarkStreamInterrupted(ctx context.Context) {
	mutate(ctx, func(f *Fields) {
		f.stream = true
		f.streamInterrupted = true
	})
}

// RecordError records an internal error detail; the middleware emits an
// error log with the scrubbed detail.
func RecordError(ctx context.Context, err error) {
	if err == nil {
		return
	}
	mutate(ctx, func(f *Fields) { f.internalErr = err })
}

// SetString adds an extra scrubbed string field (omitted when empty).
func SetString(ctx context.Context, key, value string) {
	if key == "" || value == "" {
		return
	}
	mutate(ctx, func(f *Fields) {
		if f.extra == nil {
			f.extra = map[string]string{}
		}
		f.extra[key] = value
	})
}

// Summary is the request summary snapshot emitted as the one-per-request log
// and passed to the on-finish hook (metrics).
type Summary struct {
	Service           string
	RequestID         string
	OrgID             string
	ProjectID         string
	APIKeyID          string
	Model             string
	Endpoint          string
	HTTPStatus        int
	ErrorCode         string
	LatencyMs         int
	TTFTMs            int
	HasTTFT           bool
	HasStream         bool
	StreamInterrupted bool
}

// fields builds the logx fields for the summary (scrubbed).
func (s Summary) fields() []logx.LogField {
	fields := make([]logx.LogField, 0, 14)
	fields = append(fields, logx.Field(FieldService, s.Service))
	if s.RequestID != "" {
		fields = append(fields, logx.Field(FieldRequestID, s.RequestID))
	}
	if s.OrgID != "" {
		fields = append(fields, logx.Field(FieldOrgID, redact.Scrub(s.OrgID)))
	}
	if s.ProjectID != "" {
		fields = append(fields, logx.Field(FieldProjectID, redact.Scrub(s.ProjectID)))
	}
	if s.APIKeyID != "" {
		fields = append(fields, logx.Field(FieldAPIKeyID, redact.Scrub(s.APIKeyID)))
	}
	if s.Model != "" {
		fields = append(fields, logx.Field(FieldModel, redact.Scrub(s.Model)))
	}
	fields = append(fields, logx.Field(FieldEndpoint, redact.Scrub(s.Endpoint)))
	fields = append(fields, logx.Field(FieldHTTPStatus, s.HTTPStatus))
	if s.ErrorCode != "" {
		fields = append(fields, logx.Field(FieldErrorCode, redact.Scrub(s.ErrorCode)))
	}
	fields = append(fields, logx.Field(FieldLatencyMs, s.LatencyMs))
	if s.HasTTFT {
		fields = append(fields, logx.Field(FieldTTFTMs, s.TTFTMs))
	}
	return fields
}

func summaryFrom(ctx context.Context, service string, status, latencyMs int, f *Fields) (Summary, []logx.LogField, error) {
	sum := Summary{
		Service:    service,
		RequestID:  reqid.FromContext(ctx),
		HTTPStatus: status,
		LatencyMs:  latencyMs,
	}
	if sum.HTTPStatus == 0 {
		sum.HTTPStatus = http.StatusOK
	}
	var extra []logx.LogField
	var internalErr error
	if f != nil {
		f.mu.Lock()
		sum.OrgID, sum.ProjectID, sum.APIKeyID = f.orgID, f.projectID, f.apiKeyID
		sum.Model = f.model
		sum.Endpoint = f.endpoint
		sum.ErrorCode = f.errorCode
		sum.TTFTMs, sum.HasTTFT = f.ttftMs, f.hasTTFT
		sum.HasStream, sum.StreamInterrupted = f.stream, f.streamInterrupted
		internalErr = f.internalErr
		for k, v := range f.extra {
			extra = append(extra, logx.Field(redact.Scrub(k), redact.Scrub(v)))
		}
		f.mu.Unlock()
	}
	return sum, extra, internalErr
}

// emitSummary writes the summary info log and, when an error was recorded or
// the status is 5xx, the error log with the scrubbed internal detail.
func emitSummary(ctx context.Context, sum Summary, extra []logx.LogField, internalErr error) {
	logger := logx.WithContext(ctx)
	fields := append(extra, sum.fields()...)
	logger.Infow(SummaryMessage, fields...)
	if internalErr != nil || sum.HTTPStatus >= http.StatusBadRequest {
		errFields := make([]logx.LogField, 0, 4)
		if sum.RequestID != "" {
			errFields = append(errFields, logx.Field(FieldRequestID, sum.RequestID))
		}
		if sum.ErrorCode != "" {
			errFields = append(errFields, logx.Field(FieldErrorCode, redact.Scrub(sum.ErrorCode)))
		}
		if internalErr != nil {
			errFields = append(errFields, logx.Field("error", redact.Scrub(internalErr.Error())))
		}
		logger.Errorw("request failed", errFields...)
	}
}

// EmitSummary writes the one-per-request summary log for ctx with explicit
// service/status/latency (for code paths running outside Middleware).
func EmitSummary(ctx context.Context, service string, status, latencyMs int) {
	f := FieldsFromContext(ctx)
	sum, extra, internalErr := summaryFrom(ctx, service, status, latencyMs, f)
	emitSummary(ctx, sum, extra, internalErr)
}

// ---------------------------------------------------------------------------
// Middleware
// ---------------------------------------------------------------------------

type options struct {
	ignorePaths map[string]bool
	onStart     func(endpoint string)
	onFinish    func(Summary)
}

// Option configures the logging middleware.
type Option func(*options)

// WithIgnorePath excludes a path from the summary log (probes may opt out).
func WithIgnorePath(paths ...string) Option {
	return func(o *options) {
		for _, p := range paths {
			o.ignorePaths[p] = true
		}
	}
}

// WithOnStart registers a hook run when a request enters the middleware with
// the route-labelled endpoint (e.g. in-flight concurrency gauge).
func WithOnStart(fn func(endpoint string)) Option {
	return func(o *options) { o.onStart = fn }
}

// WithOnFinish registers a hook receiving the request summary (e.g. business
// metrics recording).
func WithOnFinish(fn func(Summary)) Option {
	return func(o *options) { o.onFinish = fn }
}

// Middleware returns a go-zero rest.Middleware that attaches the request log
// state, captures the response status and emits the one-per-request summary
// log on completion. It runs after the request-ID middleware.
func Middleware(service string, opts ...Option) func(http.HandlerFunc) http.HandlerFunc {
	return func(next http.HandlerFunc) http.HandlerFunc {
		return Wrap(service, next, opts...).ServeHTTP
	}
}

// Wrap wraps next as an http.Handler with the logging middleware.
func Wrap(service string, next http.HandlerFunc, opts ...Option) http.Handler {
	o := &options{ignorePaths: map[string]bool{}}
	for _, opt := range opts {
		opt(o)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		ctx, f := WithFields(r.Context())
		if rid := reqid.FromContext(ctx); rid != "" {
			ctx = logx.ContextWithFields(ctx, logx.Field(FieldRequestID, rid))
		}
		f.mu.Lock()
		f.endpoint = RouteLabelFor(r)
		f.mu.Unlock()
		r = r.WithContext(ctx)
		if o.onStart != nil {
			o.onStart(RouteLabelFor(r))
		}

		rec := &responseRecorder{ResponseWriter: w}
		finish := func(panicked bool) {
			status := rec.status
			if status == 0 {
				if panicked {
					status = http.StatusInternalServerError
				} else {
					status = http.StatusOK
				}
			}
			latency := int(time.Since(start).Milliseconds())
			sum, extra, internalErr := summaryFrom(ctx, service, status, latency, f)
			if !o.ignorePaths[sum.Endpoint] {
				emitSummary(ctx, sum, extra, internalErr)
			}
			if o.onFinish != nil {
				o.onFinish(sum)
			}
		}
		defer func() {
			if rec := recover(); rec != nil {
				finish(true)
				panic(rec)
			}
		}()
		next.ServeHTTP(rec, r)
		finish(false)
	})
}

// responseRecorder captures the status code and forwards Flush.
type responseRecorder struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (r *responseRecorder) WriteHeader(code int) {
	if !r.wrote {
		r.status = code
		r.wrote = true
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *responseRecorder) Write(b []byte) (int, error) {
	if !r.wrote {
		r.status = http.StatusOK
		r.wrote = true
	}
	return r.ResponseWriter.Write(b)
}

func (r *responseRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap exposes the underlying writer to http.ResponseController.
func (r *responseRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// TrimPath normalises a URL path for logging (empty path becomes "/").
func TrimPath(p string) string {
	if p == "" {
		return "/"
	}
	if !strings.HasPrefix(p, "/") {
		return "/" + p
	}
	return p
}
