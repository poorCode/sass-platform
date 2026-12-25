// Package fakerouter is the shared fake Router used by gateway tests, the
// E2E stack and load scripts. The scenario code here is the single source of
// truth for all Router behaviours: gateway tests run it in-process through
// httptest.Server and cmd/fakerouter exposes the same scenarios as a binary.
//
// A Handler records every request it receives (method, path, headers, body)
// so tests can assert what the gateway forwarded: forced include_usage,
// model -> router_model_id substitution, internal service credentials, and
// x-request-id / traceparent propagation.
package fakerouter

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// Scenario identifies one Router behaviour.
type Scenario string

// Scenario catalogue (docs/operations/testing-strategy.md §2.1).
const (
	ScenarioNonStreamOK           Scenario = "non_stream_ok"
	ScenarioStreamOKWithUsage     Scenario = "stream_ok_with_usage"
	ScenarioStreamOKNoUsage       Scenario = "stream_ok_no_usage"
	ScenarioStreamMidErrorFrame   Scenario = "stream_mid_error_frame"
	ScenarioStreamAbruptClose     Scenario = "stream_abrupt_close"
	ScenarioSlowFirstByte         Scenario = "slow_first_byte"
	ScenarioIdleBetweenChunks     Scenario = "idle_between_chunks"
	ScenarioBadRequestKnownCode   Scenario = "bad_request_known_code"
	ScenarioBadRequestUnknownCode Scenario = "bad_request_unknown_code"
	ScenarioUnauthorized          Scenario = "unauthorized"
	ScenarioForbidden             Scenario = "forbidden"
	ScenarioNotFound              Scenario = "not_found"
	ScenarioRateLimited           Scenario = "rate_limited"
	ScenarioInternalServerError   Scenario = "internal_server_error"
	ScenarioBadGateway            Scenario = "bad_gateway"
	ScenarioServiceUnavailable    Scenario = "service_unavailable"
	ScenarioGatewayTimeout        Scenario = "gateway_timeout"
	ScenarioConnectionRefused     Scenario = "connection_refused"
	ScenarioHangAfterConnect      Scenario = "hang_after_connect"
)

var allScenarios = []Scenario{
	ScenarioNonStreamOK,
	ScenarioStreamOKWithUsage,
	ScenarioStreamOKNoUsage,
	ScenarioStreamMidErrorFrame,
	ScenarioStreamAbruptClose,
	ScenarioSlowFirstByte,
	ScenarioIdleBetweenChunks,
	ScenarioBadRequestKnownCode,
	ScenarioBadRequestUnknownCode,
	ScenarioUnauthorized,
	ScenarioForbidden,
	ScenarioNotFound,
	ScenarioRateLimited,
	ScenarioInternalServerError,
	ScenarioBadGateway,
	ScenarioServiceUnavailable,
	ScenarioGatewayTimeout,
	ScenarioConnectionRefused,
	ScenarioHangAfterConnect,
}

// AllScenarios returns the full scenario catalogue in declaration order.
func AllScenarios() []Scenario {
	return slices.Clone(allScenarios)
}

// IsValid reports whether s is a known scenario.
func IsValid(s Scenario) bool {
	return slices.Contains(allScenarios, s)
}

// ParseScenario parses a scenario name from configuration or CLI flags.
func ParseScenario(v string) (Scenario, error) {
	s := Scenario(v)
	if !IsValid(s) {
		return "", fmt.Errorf("fakerouter: unknown scenario %q", v)
	}
	return s, nil
}

// Usage is the token usage reported by the fake Router.
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// defaultUsage is the deterministic usage reported by the fake Router.
var defaultUsage = Usage{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15}

// defaultChunks is the streamed delta sequence when Options.Chunks is empty.
var defaultChunks = []string{"", "Hello"}

// Options configures a Handler.
type Options struct {
	// Scenario selects the Router behaviour; empty defaults to non_stream_ok.
	Scenario Scenario
	// Delay is the per-scenario latency knob:
	//   - slow_first_byte: pause before writing response headers;
	//   - idle_between_chunks: pause between the first and second SSE frames;
	//   - hang_after_connect: how long to hang before answering 504; zero or
	//     negative hangs until the client cancels.
	Delay time.Duration
	// Usage overrides the usage reported in responses when TotalTokens > 0.
	Usage Usage
	// Chunks is the ordered content-delta sequence for streaming scenarios
	// (defaults to ["", "Hello"]). Non-streaming responses join the chunks
	// into the assistant message content.
	Chunks []string
}

// ClosedAddr returns an address on which nothing is listening, for the
// connection_refused scenario. The listener is bound and closed immediately,
// so a client dialing the address gets a dial-time "connection refused".
func ClosedAddr() (string, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	addr := l.Addr().String()
	if err := l.Close(); err != nil {
		return "", err
	}
	return addr, nil
}

// RecordedRequest is a request as the fake Router received it.
type RecordedRequest struct {
	Method  string
	Path    string
	Headers http.Header
	Body    []byte
}

// Handler serves the configured scenario and records incoming requests.
type Handler struct {
	opts Options

	mu       sync.Mutex
	requests []RecordedRequest
}

// New returns a Handler for the given options.
func New(opts Options) *Handler {
	if opts.Scenario == "" {
		opts.Scenario = ScenarioNonStreamOK
	}
	if opts.Usage.TotalTokens == 0 {
		opts.Usage = defaultUsage
	}
	if len(opts.Chunks) == 0 {
		opts.Chunks = defaultChunks
	}
	return &Handler{opts: opts}
}

// Requests returns a copy of the requests recorded so far.
func (h *Handler) Requests() []RecordedRequest {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]RecordedRequest, len(h.requests))
	for i, r := range h.requests {
		out[i] = RecordedRequest{
			Method:  r.Method,
			Path:    r.Path,
			Headers: r.Headers.Clone(),
			Body:    slices.Clone(r.Body),
		}
	}
	return out
}

func (h *Handler) record(r *http.Request) []byte {
	var body []byte
	if r.Body != nil {
		if b, err := io.ReadAll(r.Body); err == nil {
			body = b
		}
	}
	h.mu.Lock()
	h.requests = append(h.requests, RecordedRequest{
		Method:  r.Method,
		Path:    r.URL.Path,
		Headers: r.Header.Clone(),
		Body:    slices.Clone(body),
	})
	h.mu.Unlock()
	return body
}

// modelFromBody echoes the model the caller sent, as a real Router does with
// the name it received (the gateway substitutes router_model_id before sending).
func modelFromBody(body []byte) string {
	var req struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal(body, &req); err != nil || req.Model == "" {
		return "fake-model"
	}
	return req.Model
}

// ServeHTTP implements http.Handler.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	model := modelFromBody(h.record(r))
	created := time.Now().Unix()

	switch h.opts.Scenario {
	case ScenarioNonStreamOK:
		writeJSON(w, http.StatusOK, chatCompletion(model, h.content(), created, h.opts.Usage))
	case ScenarioSlowFirstByte:
		if h.wait(r) {
			writeJSON(w, http.StatusOK, chatCompletion(model, h.content(), created, h.opts.Usage))
		}
	case ScenarioStreamOKWithUsage, ScenarioStreamOKNoUsage, ScenarioStreamMidErrorFrame, ScenarioStreamAbruptClose:
		h.serveStream(w, r, model, created)
	case ScenarioIdleBetweenChunks:
		h.serveIdleStream(w, r, model, created)
	case ScenarioHangAfterConnect:
		if h.hang(r) {
			writeError(w, http.StatusGatewayTimeout, "upstream_timeout", "upstream_timeout", "upstream did not respond")
		}
	case ScenarioBadRequestKnownCode:
		writeError(w, http.StatusBadRequest, "invalid_request_error", "context_length_exceeded",
			"This model's maximum context length was exceeded.")
	case ScenarioBadRequestUnknownCode:
		writeError(w, http.StatusBadRequest, "invalid_request_error", "some_vendor_error",
			"vendor-specific rejection")
	case ScenarioUnauthorized:
		writeError(w, http.StatusUnauthorized, "authentication_error", "invalid_api_key", "invalid credentials")
	case ScenarioForbidden:
		writeError(w, http.StatusForbidden, "permission_error", "forbidden", "forbidden")
	case ScenarioNotFound:
		writeError(w, http.StatusNotFound, "not_found_error", "not_found", "not found")
	case ScenarioRateLimited:
		w.Header().Set("Retry-After", "2")
		writeError(w, http.StatusTooManyRequests, "rate_limit_error", "rate_limit_exceeded", "rate limited by upstream")
	case ScenarioInternalServerError:
		writeError(w, http.StatusInternalServerError, "server_error", "internal_error", "internal error")
	case ScenarioBadGateway:
		writeError(w, http.StatusBadGateway, "upstream_error", "upstream_error", "bad gateway")
	case ScenarioServiceUnavailable:
		writeError(w, http.StatusServiceUnavailable, "service_unavailable_error", "service_unavailable", "service unavailable")
	case ScenarioGatewayTimeout:
		writeError(w, http.StatusGatewayTimeout, "upstream_timeout", "upstream_timeout", "upstream timeout")
	case ScenarioConnectionRefused:
		// In-process fallback: close the accepted socket so the client sees a
		// reset. For a true dial-time refusal point clients at ClosedAddr().
		abortConnection(w)
	default:
		writeError(w, http.StatusInternalServerError, "server_error", "internal_error", "unknown scenario")
	}
}

// wait sleeps for opts.Delay, returning false if the client went away first.
func (h *Handler) wait(r *http.Request) bool {
	if h.opts.Delay <= 0 {
		return true
	}
	t := time.NewTimer(h.opts.Delay)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-r.Context().Done():
		return false
	}
}

// hang blocks until the configured hang duration elapses or the client
// cancels; a non-positive duration hangs until the client cancels.
func (h *Handler) hang(r *http.Request) bool {
	if h.opts.Delay > 0 {
		return h.wait(r)
	}
	<-r.Context().Done()
	return false
}

func (h *Handler) content() string {
	return strings.Join(h.opts.Chunks, "")
}

func (h *Handler) serveStream(w http.ResponseWriter, _ *http.Request, model string, created int64) {
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)

	h.writeDeltas(w, flusher, model, created)

	switch h.opts.Scenario {
	case ScenarioStreamOKWithUsage:
		writeFrame(w, flusher, streamChunk(model, created, map[string]any{}, strPtr("stop")))
		writeFrame(w, flusher, usageChunk(model, created, h.opts.Usage))
		writeDone(w, flusher)
	case ScenarioStreamOKNoUsage:
		writeFrame(w, flusher, streamChunk(model, created, map[string]any{}, strPtr("stop")))
		writeDone(w, flusher)
	case ScenarioStreamMidErrorFrame:
		writeFrame(w, flusher, map[string]any{
			"error": map[string]any{
				"message": "upstream stream failed",
				"type":    "upstream_error",
				"param":   nil,
				"code":    "upstream_error",
			},
		})
	case ScenarioStreamAbruptClose:
		abortConnection(w)
	}
}

// writeDeltas streams the configured chunk sequence: the first chunk carries
// the assistant role, remaining chunks carry content deltas.
func (h *Handler) writeDeltas(w http.ResponseWriter, flusher http.Flusher, model string, created int64) {
	writeFrame(w, flusher, streamChunk(model, created, map[string]any{
		"role": "assistant", "content": h.opts.Chunks[0],
	}, nil))
	for _, delta := range h.opts.Chunks[1:] {
		writeFrame(w, flusher, streamChunk(model, created, map[string]any{"content": delta}, nil))
	}
}

func (h *Handler) serveIdleStream(w http.ResponseWriter, r *http.Request, model string, created int64) {
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)

	writeFrame(w, flusher, streamChunk(model, created, map[string]any{
		"role": "assistant", "content": h.opts.Chunks[0],
	}, nil))
	if !h.wait(r) {
		return
	}
	for _, delta := range h.opts.Chunks[1:] {
		writeFrame(w, flusher, streamChunk(model, created, map[string]any{"content": delta}, nil))
	}
	writeFrame(w, flusher, streamChunk(model, created, map[string]any{}, strPtr("stop")))
	writeFrame(w, flusher, usageChunk(model, created, h.opts.Usage))
	writeDone(w, flusher)
}

func chatCompletion(model, content string, created int64, usage Usage) map[string]any {
	return map[string]any{
		"id":      "chatcmpl-fake",
		"object":  "chat.completion",
		"created": created,
		"model":   model,
		"choices": []map[string]any{
			{
				"index": 0,
				"message": map[string]any{
					"role":    "assistant",
					"content": content,
				},
				"finish_reason": "stop",
			},
		},
		"usage": usage,
	}
}

func streamChunk(model string, created int64, delta map[string]any, finishReason *string) map[string]any {
	return map[string]any{
		"id":      "chatcmpl-fake",
		"object":  "chat.completion.chunk",
		"created": created,
		"model":   model,
		"choices": []map[string]any{
			{"index": 0, "delta": delta, "finish_reason": finishReason},
		},
	}
}

func usageChunk(model string, created int64, usage Usage) map[string]any {
	return map[string]any{
		"id":      "chatcmpl-fake",
		"object":  "chat.completion.chunk",
		"created": created,
		"model":   model,
		"choices": []any{},
		"usage":   usage,
	}
}

func strPtr(s string) *string { return &s }

func writeFrame(w http.ResponseWriter, flusher http.Flusher, payload any) {
	b, err := json.Marshal(payload)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
	if flusher != nil {
		flusher.Flush()
	}
}

func writeDone(w http.ResponseWriter, flusher http.Flusher) {
	_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	if flusher != nil {
		flusher.Flush()
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, errType, code, message string) {
	writeJSON(w, status, map[string]any{
		"error": map[string]any{
			"message": message,
			"type":    errType,
			"param":   nil,
			"code":    code,
		},
	})
}

// abortConnection closes the connection without a graceful terminator, models
// an upstream that drops the stream or refuses the socket.
func abortConnection(w http.ResponseWriter) {
	if hj, ok := w.(http.Hijacker); ok {
		if conn, _, err := hj.Hijack(); err == nil {
			_ = conn.Close()
			return
		}
	}
	panic(http.ErrAbortHandler)
}
