package proxy

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/poorCode/sass-platform/backend/gateway/internal/config"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/estimator"
	"github.com/poorCode/sass-platform/backend/internal/metering"
	"github.com/zeromicro/go-zero/core/breaker"
	"github.com/zeromicro/go-zero/core/logc"
)

// maxUpstreamBody bounds a non-streaming upstream response read (8MB request
// limit plus a generous completion payload).
const maxUpstreamBody = 32 << 20

// maxUpstreamErrorBody bounds the upstream error body read on non-2xx.
const maxUpstreamErrorBody = 1 << 20

// errFirstByteTimeout is returned when the upstream accepted the connection
// but did not send response headers within the stream first-byte budget.
var errFirstByteTimeout = errors.New("gateway: upstream first byte timeout")

// endpoint is one Router instance with its own circuit breaker
// (data-plane-gateway §3: one core/breaker per Router instance).
type endpoint struct {
	url string
	br  breaker.Breaker
}

// Forwarder forwards requests to the upstream Router pool
// (docs/architecture/data-plane-gateway.md §3): round-robin endpoint selection
// with per-instance circuit breakers, retry once on another instance when no
// response bytes were received yet, and streaming/non-streaming forwarding.
type Forwarder struct {
	cfg       config.RouterConf
	client    *http.Client
	endpoints []*endpoint
	next      atomic.Uint64
	est       *estimator.Estimator
	mu        sync.Mutex
	observer  func(instance, result string, latencyMs int)
}

// SetObserver sets a callback invoked once per upstream attempt (across
// retries, one call per attempt) with the Router instance URL, the result
// classification (success, upstream_error, upstream_timeout, service_unavailable,
// ...) and the latency in milliseconds
// (router_requests_total / router_request_duration_ms metrics).
func (f *Forwarder) SetObserver(fn func(instance, result string, latencyMs int)) {
	f.mu.Lock()
	f.observer = fn
	f.mu.Unlock()
}

func (f *Forwarder) observe(instance, result string, latencyMs int) {
	f.mu.Lock()
	fn := f.observer
	f.mu.Unlock()
	if fn != nil {
		fn(instance, result, latencyMs)
	}
}

// NewForwarder builds a Forwarder with an HTTP/1.1 keep-alive pool sized per
// data-plane-gateway §3 (MaxIdleConnsPerHost=100, MaxConnsPerHost=500,
// IdleConnTimeout=90s, connect timeout from config). Upstream response header
// timeouts are controlled per request via context (non-stream total timeout)
// or a first-byte timer (streams).
func NewForwarder(cfg config.RouterConf, est *estimator.Estimator) *Forwarder {
	if cfg.TokenHeader == "" {
		cfg.TokenHeader = "X-Platform-Service-Token"
	}
	if cfg.ConnectTimeout <= 0 {
		cfg.ConnectTimeout = time.Second
	}
	if cfg.NonStreamTimeout <= 0 {
		cfg.NonStreamTimeout = 300 * time.Second
	}
	if cfg.StreamFirstByteTimeout <= 0 {
		cfg.StreamFirstByteTimeout = 60 * time.Second
	}
	if cfg.StreamIdleTimeout <= 0 {
		cfg.StreamIdleTimeout = 120 * time.Second
	}
	if cfg.StreamTotalTimeout <= 0 {
		cfg.StreamTotalTimeout = 30 * time.Minute
	}
	if cfg.MaxRetries <= 0 {
		cfg.MaxRetries = 1
	}
	if cfg.MaxIdleConnsPerHost <= 0 {
		cfg.MaxIdleConnsPerHost = 100
	}
	if cfg.MaxConnsPerHost <= 0 {
		cfg.MaxConnsPerHost = 500
	}
	if cfg.IdleConnTimeout <= 0 {
		cfg.IdleConnTimeout = 90 * time.Second
	}
	tr := &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		MaxIdleConns:        cfg.MaxConnsPerHost,
		MaxIdleConnsPerHost: cfg.MaxIdleConnsPerHost,
		MaxConnsPerHost:     cfg.MaxConnsPerHost,
		IdleConnTimeout:     cfg.IdleConnTimeout,
		// Upstream is HTTP/1.1 only: HTTP/2 flow control/multiplexing
		// interferes with long SSE streams (data-plane-gateway §3).
		ForceAttemptHTTP2: false,
		TLSNextProto:      make(map[string]func(authority string, c *tls.Conn) http.RoundTripper),
		TLSClientConfig:   &tls.Config{NextProtos: []string{"http/1.1"}},
		DialContext: (&net.Dialer{
			Timeout:   cfg.ConnectTimeout,
			KeepAlive: 30 * time.Second,
		}).DialContext,
	}
	if est == nil {
		est = estimator.New()
	}
	eps := make([]*endpoint, 0, len(cfg.Endpoints))
	for _, raw := range cfg.Endpoints {
		u := strings.TrimRight(raw, "/")
		eps = append(eps, &endpoint{
			url: u,
			br:  breaker.NewBreaker(breaker.WithName("router:" + u)),
		})
	}
	return &Forwarder{cfg: cfg, client: &http.Client{Transport: tr}, endpoints: eps, est: est}
}

// RequestKind selects the endpoint-specific response processing.
type RequestKind string

// Request kinds.
const (
	KindChat       RequestKind = "chat"
	KindEmbeddings RequestKind = "embeddings"
)

// ForwardInput is the per-request forwarding input.
type ForwardInput struct {
	// RequestID is the platform request id sent as x-request-id.
	RequestID string
	// Traceparent is the outgoing W3C traceparent (built by Traceparent).
	Traceparent string
	// Path is the upstream path (r.URL.Path).
	Path string
	// Body is the original client request body (minimally parsed only).
	Body []byte
	// RouterModelID replaces the body's "model" field.
	RouterModelID string
	// ModelName is the external model name used for usage estimation.
	ModelName string
	// Kind is chat or embeddings (selects usage backfill semantics).
	Kind RequestKind
}

// StreamInput is the per-request forwarding input for SSE streaming requests.
type StreamInput struct {
	// RequestID is the platform request id sent as x-request-id.
	RequestID string
	// Traceparent is the outgoing W3C traceparent.
	Traceparent string
	// Path is the upstream path (r.URL.Path).
	Path string
	// Body is the original client request body (minimally parsed only).
	Body []byte
	// RouterModelID replaces the body's "model" field.
	RouterModelID string
}

// StreamResult is the outcome of a streaming upstream call: the caller reads
// the raw SSE body (Close when done) or maps a non-2xx error via StatusCode.
type StreamResult struct {
	// StatusCode is the upstream HTTP status.
	StatusCode int
	// Header is the upstream response headers.
	Header http.Header
	// Body is the upstream SSE body for 2xx responses; nil otherwise.
	Body io.ReadCloser
	// UpstreamRequestID is the Router response x-request-id, if any.
	UpstreamRequestID string
	// ErrorBody is the upstream error response body for non-2xx responses
	// (bounded, for the whitelisted upstream_error summary).
	ErrorBody []byte
}

// Result is the outcome of one upstream non-stream call.
type Result struct {
	// StatusCode is the upstream HTTP status.
	StatusCode int
	// Header is the upstream response headers.
	Header http.Header
	// Body is the response body; for 2xx it is the upstream bytes except
	// when usage was backfilled (then the JSON object is re-encoded).
	Body []byte
	// UpstreamRequestID is the Router response x-request-id, if any.
	UpstreamRequestID string
	// Usage is the resolved usage (upstream or estimated). Nil only on error.
	Usage *Usage
	// Estimated is true when Usage was estimated locally (T-GW-10).
	Estimated bool
	// UsageNote is the metering usage_note ("" when upstream supplied usage).
	UsageNote string
	// UpstreamUsage is the raw upstream usage object, when supplied.
	UpstreamUsage json.RawMessage
}

// Usage is the OpenAI usage object.
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens,omitempty"`
	TotalTokens      int `json:"total_tokens"`
}

// embeddingUsage is the embeddings usage shape (no completion_tokens).
type embeddingUsage struct {
	PromptTokens int `json:"prompt_tokens"`
	TotalTokens  int `json:"total_tokens"`
}

// Forward sends the request to the next Router endpoint (round-robin) and
// returns the result. Transport errors map to 504 upstream_timeout (timeouts)
// or 502 upstream_error; non-2xx upstream statuses are mapped by
// MapUpstreamStatus (data-plane-gateway §10). A transport failure before any
// response byte is received is retried once on another instance with the same
// x-request-id (T-GW-05). For 2xx responses the usage is
// validated/backfilled (T-GW-10).
func (f *Forwarder) Forward(ctx context.Context, in ForwardInput) (*Result, *apperror.Error) {
	body, err := RewriteModel(in.Body, in.RouterModelID)
	if err != nil {
		logc.Errorw(ctx, "gateway: rewrite upstream body failed", logc.Field("error", err))
		return nil, apperror.NewV1("internal_error", "")
	}

	rctx, cancel := context.WithTimeout(ctx, f.cfg.NonStreamTimeout)
	defer cancel()
	resp, cancelReq, appErr := f.do(rctx, in, body, false, 0)
	if appErr != nil {
		return nil, appErr
	}
	defer cancelReq()
	defer resp.Body.Close()

	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamBody+1))
	if readErr != nil {
		if errors.Is(readErr, context.DeadlineExceeded) || errors.Is(rctx.Err(), context.DeadlineExceeded) {
			return &Result{StatusCode: resp.StatusCode, Header: resp.Header.Clone(), UpstreamRequestID: resp.Header.Get("x-request-id")},
				apperror.NewV1("upstream_timeout", "")
		}
		logc.Errorw(ctx, "gateway: read upstream response failed", logc.Field("error", readErr))
		return &Result{StatusCode: resp.StatusCode, Header: resp.Header.Clone(), UpstreamRequestID: resp.Header.Get("x-request-id")},
			apperror.NewV1("upstream_error", "")
	}
	if len(raw) > maxUpstreamBody {
		return &Result{StatusCode: resp.StatusCode, Header: resp.Header.Clone(), UpstreamRequestID: resp.Header.Get("x-request-id")},
			apperror.NewV1("upstream_error", "")
	}

	res := &Result{
		StatusCode:        resp.StatusCode,
		Header:            resp.Header.Clone(),
		Body:              raw,
		UpstreamRequestID: resp.Header.Get("x-request-id"),
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return res, MapUpstreamStatus(resp.StatusCode, raw, resp.Header.Get("Retry-After"))
	}
	if in.Kind == KindChat {
		res.Usage, res.Estimated, res.UsageNote, res.UpstreamUsage, res.Body = f.resolveChatUsage(in.ModelName, in.Body, raw)
	} else {
		res.Usage, res.Estimated, res.UsageNote, res.UpstreamUsage, res.Body = f.resolveEmbeddingsUsage(in.ModelName, in.Body, raw)
	}
	return res, nil
}

// ForwardStream sends a streaming (SSE) request to the next Router endpoint.
// The request body's model is replaced with routerModelID and
// stream_options.include_usage is forced to true (T-GW-02, data-plane-gateway
// §4). The first-byte timeout bounds waiting for response headers; subsequent
// frames are bounded by the caller (idle/total timeouts). A non-2xx response
// is mapped via MapUpstreamStatus and its body is discarded; the returned
// result still carries UpstreamRequestID. A transport failure before any
// response byte is received is retried once on another instance (T-GW-05).
func (f *Forwarder) ForwardStream(ctx context.Context, in StreamInput) (*StreamResult, *apperror.Error) {
	body, err := RewriteStreamBody(in.Body, in.RouterModelID)
	if err != nil {
		logc.Errorw(ctx, "gateway: rewrite upstream stream body failed", logc.Field("error", err))
		return nil, apperror.NewV1("internal_error", "")
	}
	fi := ForwardInput{
		RequestID:     in.RequestID,
		Traceparent:   in.Traceparent,
		Path:          in.Path,
		Body:          in.Body,
		RouterModelID: in.RouterModelID,
		Kind:          KindChat,
	}
	resp, cancelReq, appErr := f.do(ctx, fi, body, true, f.cfg.StreamFirstByteTimeout)
	if appErr != nil {
		return nil, appErr
	}
	res := &StreamResult{
		StatusCode:        resp.StatusCode,
		Header:            resp.Header.Clone(),
		UpstreamRequestID: resp.Header.Get("x-request-id"),
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamErrorBody))
		_ = resp.Body.Close()
		cancelReq()
		res.ErrorBody = raw
		return res, MapUpstreamStatus(resp.StatusCode, raw, resp.Header.Get("Retry-After"))
	}
	res.Body = &cancelBody{ReadCloser: resp.Body, cancel: cancelReq}
	return res, nil
}

// cancelBody closes an upstream response body and cancels its request context.
type cancelBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *cancelBody) Close() error {
	err := b.ReadCloser.Close()
	if b.cancel != nil {
		b.cancel()
	}
	return err
}

// do sends one logical request to the Router pool: it picks endpoints
// round-robin, honours per-instance circuit breakers (skipping endpoints whose
// breaker is open), retries on another instance when a transport failure
// happened before any response byte was received, and returns the upstream
// response for any HTTP status. A non-nil cancel func releases the request
// context and must be called when the response is no longer needed.
func (f *Forwarder) do(ctx context.Context, in ForwardInput, body []byte, stream bool, headerTimeout time.Duration) (*http.Response, context.CancelFunc, *apperror.Error) {
	if len(f.endpoints) == 0 {
		return nil, nil, unavailableError()
	}
	n := len(f.endpoints)
	start := int((f.next.Add(1) - 1) % uint64(n))
	retriesLeft := f.cfg.MaxRetries
	var lastErr *apperror.Error
	for i := 0; i < n; i++ {
		if err := ctx.Err(); err != nil {
			return nil, nil, mapTransportError(ctx, err)
		}
		ep := f.endpoints[(start+i)%n]
		epStart := time.Now()
		promise, err := ep.br.Allow()
		if err != nil {
			// Breaker open: fast-fail this instance and try another one.
			f.observe(ep.url, "breaker_open", int(time.Since(epStart).Milliseconds()))
			lastErr = unavailableError()
			continue
		}
		resp, cancelReq, reqErr := f.doRequest(ctx, ep.url, in, body, stream, headerTimeout)
		if reqErr != nil {
			promise.Reject(reqErr.Error())
			lastErr = mapTransportError(ctx, reqErr)
			f.observe(ep.url, lastErr.Code, int(time.Since(epStart).Milliseconds()))
			if retriesLeft > 0 && i < n-1 && retryableBeforeResponse(reqErr, ctx) {
				retriesLeft--
				continue
			}
			return nil, nil, lastErr
		}
		if resp.StatusCode >= 500 {
			promise.Reject(resp.Status)
			f.observe(ep.url, "upstream_5xx", int(time.Since(epStart).Milliseconds()))
		} else {
			promise.Accept()
			f.observe(ep.url, "success", int(time.Since(epStart).Milliseconds()))
		}
		return resp, cancelReq, nil
	}
	if lastErr != nil {
		return nil, nil, lastErr
	}
	return nil, nil, unavailableError()
}

// doRequest builds and sends one upstream HTTP request to endpoint. When
// headerTimeout > 0, waiting for response headers is bounded separately from
// the request context so the stream body can keep running after headers
// arrive (first-byte timeout, T-GW-04).
func (f *Forwarder) doRequest(ctx context.Context, endpointURL string, in ForwardInput, body []byte, stream bool, headerTimeout time.Duration) (*http.Response, context.CancelFunc, error) {
	url := endpointURL + in.Path
	reqCtx, cancel := context.WithCancel(ctx)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		cancel()
		return nil, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if stream {
		req.Header.Set("Accept", "text/event-stream")
	} else {
		req.Header.Set("Accept", "application/json")
	}
	req.Header.Set("x-request-id", in.RequestID)
	if in.Traceparent != "" {
		req.Header.Set("traceparent", in.Traceparent)
	}
	if f.cfg.ServiceToken != "" {
		req.Header.Set(f.cfg.TokenHeader, f.cfg.ServiceToken)
	}
	if headerTimeout <= 0 {
		resp, err := f.client.Do(req)
		if err != nil {
			cancel()
			return nil, nil, err
		}
		return resp, cancel, nil
	}
	type doResult struct {
		resp *http.Response
		err  error
	}
	ch := make(chan doResult, 1)
	go func() {
		resp, err := f.client.Do(req)
		ch <- doResult{resp: resp, err: err}
	}()
	timer := time.NewTimer(headerTimeout)
	defer timer.Stop()
	select {
	case r := <-ch:
		if r.err != nil {
			cancel()
			return nil, nil, r.err
		}
		return r.resp, cancel, nil
	case <-timer.C:
		cancel()
		r := <-ch
		if r.resp != nil {
			_ = r.resp.Body.Close()
		}
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		return nil, nil, errFirstByteTimeout
	case <-ctx.Done():
		cancel()
		r := <-ch
		if r.resp != nil {
			_ = r.resp.Body.Close()
		}
		return nil, nil, ctx.Err()
	}
}

// retryableBeforeResponse reports whether a transport error happened before
// any response byte was received and may be retried on another instance
// (data-plane-gateway §3: dial failure, connection refused, request not sent).
// Timeouts (dial/connect/first-byte) and caller cancellations are not retried.
func retryableBeforeResponse(err error, ctx context.Context) bool {
	if ctx.Err() != nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errFirstByteTimeout) {
		return false
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return false
	}
	return true
}

// unavailableError is the platform error when the Router pool has no usable
// instance (all breakers open, no endpoints configured, or all instances
// circuit-broken): 503 service_unavailable + Retry-After: 1 +
// x-should-retry: true (data-plane-gateway §3, §11).
func unavailableError() *apperror.Error {
	e := apperror.NewV1("service_unavailable", "")
	e.RetryAfter = 1
	e.Headers = map[string]string{
		"x-should-retry": "true",
		"retry-after-ms": "1000",
	}
	return e
}

// StreamTimeouts returns the effective stream timeout settings (config values
// with documented defaults applied).
func (f *Forwarder) StreamTimeouts() (firstByte, idle, total time.Duration) {
	return f.cfg.StreamFirstByteTimeout, f.cfg.StreamIdleTimeout, f.cfg.StreamTotalTimeout
}

// mapTransportError classifies a transport-level failure: timeouts (dial
// timeout, context deadline, response header timeout) → 504 upstream_timeout;
// anything else (connection refused, reset, protocol error) → 502
// upstream_error (data-plane-gateway §10).
func mapTransportError(ctx context.Context, err error) *apperror.Error {
	logc.Errorw(ctx, "gateway: upstream request failed", logc.Field("error", err))
	if errors.Is(err, errFirstByteTimeout) {
		return apperror.NewV1("upstream_timeout", "")
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return apperror.NewV1("upstream_timeout", "")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return apperror.NewV1("upstream_timeout", "")
	}
	return apperror.NewV1("upstream_error", "")
}

// RewriteModel replaces the JSON "model" field in body with routerModelID,
// preserving every other field verbatim (T-GW-09 minimal parse): field values
// (nested objects, arrays, numbers) are kept byte-for-byte via
// json.RawMessage; only the JSON key order may change.
func RewriteModel(body []byte, routerModelID string) ([]byte, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return nil, err
	}
	encodedID, err := json.Marshal(routerModelID)
	if err != nil {
		return nil, err
	}
	fields["model"] = encodedID
	return json.Marshal(fields)
}

// RewriteStreamBody replaces the JSON "model" field with routerModelID and
// forces stream_options.include_usage to true while preserving all other
// fields (T-GW-02, T-GW-09, data-plane-gateway §4). Existing stream_options
// keys are kept; a malformed stream_options value is replaced by a fresh
// object carrying include_usage: true.
func RewriteStreamBody(body []byte, routerModelID string) ([]byte, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return nil, err
	}
	encodedID, err := json.Marshal(routerModelID)
	if err != nil {
		return nil, err
	}
	fields["model"] = encodedID
	opts := map[string]json.RawMessage{}
	if raw, ok := fields["stream_options"]; ok && len(raw) > 0 && string(raw) != "null" {
		var existing map[string]json.RawMessage
		if err := json.Unmarshal(raw, &existing); err == nil {
			opts = existing
		}
	}
	opts["include_usage"] = json.RawMessage("true")
	encodedOpts, err := json.Marshal(opts)
	if err != nil {
		return nil, err
	}
	fields["stream_options"] = encodedOpts
	return json.Marshal(fields)
}

// resolveChatUsage returns the usage for a 2xx chat completion. When the
// upstream supplied a non-zero usage it is used verbatim; otherwise the usage
// is estimated with the local estimator from the request body (input) and the
// assistant message content (output), written back into the response, and
// marked estimated with metering.NoteUsageMissingInterrupted (T-GW-10).
func (f *Forwarder) resolveChatUsage(modelName string, requestBody, raw []byte) (*Usage, bool, string, json.RawMessage, []byte) {
	fields, usage, ok := decodeUsage(raw)
	if ok {
		return &usage, false, "", fields["usage"], raw
	}
	output := chatOutputContent(fields)
	est := f.est.EstimateUsage(modelName, chatInput(requestBody), output)
	usage = Usage{
		PromptTokens:     est.InputTokens,
		CompletionTokens: est.OutputTokens,
		TotalTokens:      est.TotalTokens,
	}
	encoded, err := json.Marshal(usage)
	if err != nil {
		return &usage, true, metering.NoteUsageMissingInterrupted, nil, raw
	}
	fields["usage"] = encoded
	if reencoded, err := json.Marshal(fields); err == nil {
		raw = reencoded
	}
	return &usage, true, metering.NoteUsageMissingInterrupted, nil, raw
}

// resolveEmbeddingsUsage is the embeddings variant: usage
// {prompt_tokens, total_tokens} estimated from the request body input.
func (f *Forwarder) resolveEmbeddingsUsage(modelName string, requestBody, raw []byte) (*Usage, bool, string, json.RawMessage, []byte) {
	fields := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &fields); err != nil {
		fields = nil
	}
	var eu embeddingUsage
	if fields != nil {
		if u, ok := fields["usage"]; ok && len(u) > 0 && string(u) != "null" {
			if err := json.Unmarshal(u, &eu); err == nil && eu.PromptTokens > 0 {
				u := &Usage{PromptTokens: eu.PromptTokens, TotalTokens: eu.TotalTokens}
				return u, false, "", fields["usage"], raw
			}
		}
	}
	input := embeddingsInput(requestBody)
	est := f.est.EstimateInput(modelName, input)
	u := &Usage{PromptTokens: est.Tokens, TotalTokens: est.Tokens}
	if fields != nil {
		encoded, err := json.Marshal(embeddingUsage{PromptTokens: est.Tokens, TotalTokens: est.Tokens})
		if err == nil {
			fields["usage"] = encoded
			if reencoded, err := json.Marshal(fields); err == nil {
				raw = reencoded
			}
		}
	}
	return u, true, metering.NoteUsageMissingInterrupted, nil, raw
}

// decodeUsage parses raw as a JSON object, returning its fields and the
// upstream usage when present and non-zero (total_tokens > 0).
func decodeUsage(raw []byte) (map[string]json.RawMessage, Usage, bool) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, Usage{}, false
	}
	u, ok := fields["usage"]
	if !ok || len(u) == 0 || string(u) == "null" {
		return fields, Usage{}, false
	}
	var usage Usage
	if err := json.Unmarshal(u, &usage); err != nil || usage.TotalTokens <= 0 {
		return fields, Usage{}, false
	}
	return fields, usage, true
}

// chatOutputContent extracts the concatenated assistant message content from
// a chat.completion object's "choices".
func chatOutputContent(fields map[string]json.RawMessage) []byte {
	if fields == nil {
		return nil
	}
	choicesRaw, ok := fields["choices"]
	if !ok {
		return nil
	}
	var choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal(choicesRaw, &choices); err != nil {
		return nil
	}
	var b strings.Builder
	for _, c := range choices {
		b.WriteString(c.Message.Content)
	}
	return []byte(b.String())
}

// chatInput extracts the text of the request's "messages" contents for input
// token estimation, falling back to the raw request body when the messages
// cannot be parsed.
func chatInput(requestBody []byte) []byte {
	var req struct {
		Messages []struct {
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(requestBody, &req); err != nil || len(req.Messages) == 0 {
		return requestBody
	}
	var b strings.Builder
	for _, m := range req.Messages {
		if len(m.Content) == 0 {
			continue
		}
		var s string
		if err := json.Unmarshal(m.Content, &s); err == nil {
			b.WriteString(s)
			continue
		}
		// Multi-part content: [{type:"text", text:"..."}]; collect text parts.
		var parts []struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(m.Content, &parts); err == nil {
			for _, p := range parts {
				b.WriteString(p.Text)
			}
		}
	}
	if b.Len() == 0 {
		return requestBody
	}
	return []byte(b.String())
}

// InputText returns the request text used for input token estimation:
// chat messages content or embeddings input.
func InputText(kind RequestKind, requestBody []byte) []byte {
	if kind == KindEmbeddings {
		return embeddingsInput(requestBody)
	}
	return chatInput(requestBody)
}

// embeddingsInput extracts the textual input to estimate tokens for an
// embeddings request: "input" may be a string or an array of strings (other
// shapes fall back to the raw request body bytes).
func embeddingsInput(requestBody []byte) []byte {
	var req struct {
		Input json.RawMessage `json:"input"`
	}
	if err := json.Unmarshal(requestBody, &req); err == nil && len(req.Input) > 0 {
		var s string
		if err := json.Unmarshal(req.Input, &s); err == nil {
			return []byte(s)
		}
		var arr []string
		if err := json.Unmarshal(req.Input, &arr); err == nil {
			return []byte(strings.Join(arr, "\n"))
		}
	}
	return requestBody
}
