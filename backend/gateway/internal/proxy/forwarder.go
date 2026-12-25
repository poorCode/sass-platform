package proxy

import (
	"bytes"
	"context"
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
	"github.com/zeromicro/go-zero/core/logc"
)

// maxUpstreamBody bounds a non-streaming upstream response read (8MB request
// limit plus a generous completion payload).
const maxUpstreamBody = 32 << 20

// Forwarder forwards non-streaming requests to the upstream Router pool
// (docs/architecture/data-plane-gateway.md §3).
type Forwarder struct {
	cfg      config.RouterConf
	client   *http.Client
	next     atomic.Uint64
	est      *estimator.Estimator
	mu       sync.Mutex
	observer func(instance, result string, latencyMs int)
}

// SetObserver sets a callback invoked once per upstream attempt with the
// Router instance endpoint, the result classification (success,
// upstream_error, upstream_timeout, ...) and the latency in milliseconds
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
// IdleConnTimeout=90s, connect timeout from config).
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
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		MaxIdleConns:          500,
		MaxIdleConnsPerHost:   100,
		MaxConnsPerHost:       500,
		IdleConnTimeout:       90 * time.Second,
		ForceAttemptHTTP2:     false,
		ResponseHeaderTimeout: cfg.NonStreamTimeout,
		DialContext: (&net.Dialer{
			Timeout:   cfg.ConnectTimeout,
			KeepAlive: 30 * time.Second,
		}).DialContext,
	}
	if est == nil {
		est = estimator.New()
	}
	return &Forwarder{cfg: cfg, client: &http.Client{Transport: tr}, est: est}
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
// MapUpstreamStatus (data-plane-gateway §10). For 2xx responses the usage is
// validated/backfilled (T-GW-10).
func (f *Forwarder) Forward(ctx context.Context, in ForwardInput) (*Result, *apperror.Error) {
	if len(f.cfg.Endpoints) == 0 {
		return nil, apperror.NewV1("service_unavailable", "")
	}
	body, err := RewriteModel(in.Body, in.RouterModelID)
	if err != nil {
		logc.Errorw(ctx, "gateway: rewrite upstream body failed", logc.Field("error", err))
		return nil, apperror.NewV1("internal_error", "")
	}

	endpoint := f.pickEndpoint()
	url := strings.TrimRight(endpoint, "/") + in.Path
	rctx, cancel := context.WithTimeout(ctx, f.cfg.NonStreamTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(rctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		f.observe(endpoint, "internal_error", 0)
		return nil, apperror.NewV1("internal_error", "")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("x-request-id", in.RequestID)
	if in.Traceparent != "" {
		req.Header.Set("traceparent", in.Traceparent)
	}
	if f.cfg.ServiceToken != "" {
		req.Header.Set(f.cfg.TokenHeader, f.cfg.ServiceToken)
	}

	start := time.Now()
	resp, err := f.client.Do(req)
	if err != nil {
		appErr := mapTransportError(ctx, err)
		f.observe(endpoint, appErr.Code, int(time.Since(start).Milliseconds()))
		return nil, appErr
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamBody+1))
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(rctx.Err(), context.DeadlineExceeded) {
			f.observe(endpoint, "upstream_timeout", int(time.Since(start).Milliseconds()))
			return nil, apperror.NewV1("upstream_timeout", "")
		}
		f.observe(endpoint, "upstream_error", int(time.Since(start).Milliseconds()))
		return nil, apperror.NewV1("upstream_error", "")
	}
	if len(raw) > maxUpstreamBody {
		f.observe(endpoint, "upstream_error", int(time.Since(start).Milliseconds()))
		return nil, apperror.NewV1("upstream_error", "")
	}

	res := &Result{
		StatusCode:        resp.StatusCode,
		Header:            resp.Header.Clone(),
		Body:              raw,
		UpstreamRequestID: resp.Header.Get("x-request-id"),
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		appErr := MapUpstreamStatus(resp.StatusCode, raw, resp.Header.Get("Retry-After"))
		f.observe(endpoint, appErr.Code, int(time.Since(start).Milliseconds()))
		return res, appErr
	}
	f.observe(endpoint, "success", int(time.Since(start).Milliseconds()))
	if in.Kind == KindChat {
		res.Usage, res.Estimated, res.UsageNote, res.UpstreamUsage, res.Body = f.resolveChatUsage(in.ModelName, in.Body, raw)
	} else {
		res.Usage, res.Estimated, res.UsageNote, res.UpstreamUsage, res.Body = f.resolveEmbeddingsUsage(in.ModelName, in.Body, raw)
	}
	return res, nil
}

// pickEndpoint returns the next Router endpoint round-robin.
func (f *Forwarder) pickEndpoint() string {
	n := uint64(len(f.cfg.Endpoints))
	i := f.next.Add(1) - 1
	return f.cfg.Endpoints[i%n]
}

// mapTransportError classifies a transport-level failure: timeouts (dial
// timeout, context deadline, response header timeout) → 504 upstream_timeout;
// anything else (connection refused, reset, protocol error) → 502
// upstream_error (data-plane-gateway §10).
func mapTransportError(ctx context.Context, err error) *apperror.Error {
	logc.Errorw(ctx, "gateway: upstream request failed", logc.Field("error", err))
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
