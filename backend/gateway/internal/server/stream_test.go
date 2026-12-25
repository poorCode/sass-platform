package server_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/gateway/internal/config"
	"github.com/poorCode/sass-platform/backend/internal/metering"
	"github.com/poorCode/sass-platform/backend/internal/testutil/fakerouter"
)

func streamChatBody(model string, includeUsage *bool) map[string]any {
	b := chatBody(model)
	b["stream"] = true
	if includeUsage != nil {
		b["stream_options"] = map[string]any{"include_usage": *includeUsage}
	}
	return b
}

// parseSSEFrames splits a raw SSE body into data payloads (untrimmed).
func parseSSEFrames(t *testing.T, body []byte) []string {
	t.Helper()
	parts := strings.Split(strings.TrimRight(string(body), "\n"), "\n\n")
	var out []string
	for _, p := range parts {
		if p == "" {
			continue
		}
		if !strings.HasPrefix(p, "data: ") {
			t.Fatalf("frame without data: prefix: %q", p)
		}
		out = append(out, strings.TrimPrefix(p, "data: "))
	}
	return out
}

// T-GW-02: SSE frames are forwarded verbatim (data: prefix, order, chunk
// bytes) through the full server pipeline; usage chunk is stripped when the
// client did not request usage; [DONE] passes through; TTFT and usage are
// recorded in metering.
func TestHTTP_StreamFramesVerbatimAndUsageStripped(t *testing.T) {
	frames := []string{
		`data: {"id":"c1","object":"chat.completion.chunk","created":1,"model":"openai/gpt-x","choices":[{"index":0,"delta":{"role":"assistant","content":"He"},"finish_reason":null}]}`,
		`data: {"id":"c1","object":"chat.completion.chunk","created":1,"model":"openai/gpt-x","choices":[{"index":0,"delta":{"content":"llo"},"finish_reason":null}]}`,
		`data: {"id":"c1","object":"chat.completion.chunk","created":1,"model":"openai/gpt-x","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
		`data: {"id":"c1","object":"chat.completion.chunk","created":1,"model":"openai/gpt-x","choices":[],"usage":{"prompt_tokens":11,"completion_tokens":7,"total_tokens":18}}`,
		`data: [DONE]`,
	}
	var raw strings.Builder
	for _, f := range frames {
		raw.WriteString(f + "\n\n")
	}
	var gotBody []byte
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(raw.String()))
	}))
	defer ts.Close()
	e := startFullServer(t, withRouter(ts.URL))

	// Client did not ask for usage: the usage chunk is stripped, everything
	// else is byte-identical.
	resp := e.do(http.MethodPost, "/v1/chat/completions", streamChatBody("gpt-x", nil), authHeader(e.key))
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("Content-Type = %q", ct)
	}
	want := strings.Join(frames[:3], "\n\n") + "\n\n" + frames[4] + "\n\n"
	if string(body) != want {
		t.Fatalf("stream body mismatch\n got: %q\nwant: %q", body, want)
	}

	// Upstream received forced include_usage: true and router model id.
	var fwd map[string]any
	decodeJSON(t, gotBody, &fwd)
	opts, _ := fwd["stream_options"].(map[string]any)
	if opts["include_usage"] != true || fwd["model"] != "openai/gpt-x" {
		t.Fatalf("forwarded body = %s", gotBody)
	}

	// Metering: stream=true, ttft recorded, upstream usage, success.
	ev := waitEvent(t, e, resp.Header.Get("x-request-id"))
	cr := ev.CallRecord
	if !cr.Stream || !cr.Metered || cr.HTTPStatus != 200 || cr.TTFTMs == nil || *cr.TTFTMs < 0 {
		t.Fatalf("call record = %+v", cr)
	}
	if cr.TokenSnapshot == nil || cr.TokenSnapshot.TotalTokens != 18 || cr.TokenSnapshot.Estimated {
		t.Fatalf("token snapshot = %+v", cr.TokenSnapshot)
	}
	if ev.UsageEvent == nil || ev.UsageEvent.TotalTokens != 18 || ev.UsageEvent.InputTokens != 11 || ev.UsageEvent.OutputTokens != 7 ||
		ev.UsageEvent.Estimated || ev.UsageEvent.Status != metering.StatusSuccess {
		t.Fatalf("usage event = %+v", ev.UsageEvent)
	}
}

// T-GW-02: when the client requests include_usage, the usage chunk is passed
// through verbatim and explicit false is still overridden upstream (the chunk
// is stripped for the client).
func TestHTTP_StreamKeepsUsageWhenRequested(t *testing.T) {
	routerURL, router := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioStreamOKWithUsage})
	e := startFullServer(t, withRouter(routerURL))

	yes := true
	resp := e.do(http.MethodPost, "/v1/chat/completions", streamChatBody("gpt-x", &yes), authHeader(e.key))
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.StatusCode, body)
	}
	frames := parseSSEFrames(t, body)
	var sawUsage bool
	for _, f := range frames {
		if f == "[DONE]" {
			continue
		}
		var chunk struct {
			Choices []any          `json:"choices"`
			Usage   map[string]any `json:"usage"`
		}
		decodeJSON(t, []byte(f), &chunk)
		if len(chunk.Choices) == 0 && chunk.Usage != nil {
			sawUsage = true
		}
	}
	if !sawUsage {
		t.Fatalf("usage chunk not forwarded when requested: %s", body)
	}
	if last := frames[len(frames)-1]; last != "[DONE]" {
		t.Fatalf("last frame = %q, want [DONE]", last)
	}

	// Explicit false: upstream still gets include_usage true, client gets no
	// usage chunk.
	no := false
	resp = e.do(http.MethodPost, "/v1/chat/completions", streamChatBody("gpt-x", &no), authHeader(e.key))
	body = readBody(t, resp)
	for _, f := range parseSSEFrames(t, body) {
		if strings.Contains(f, `"usage"`) {
			t.Fatalf("usage chunk leaked for explicit false: %s", body)
		}
	}
	for _, rq := range router.Requests() {
		var fwd map[string]any
		decodeJSON(t, rq.Body, &fwd)
		opts, _ := fwd["stream_options"].(map[string]any)
		if opts["include_usage"] != true {
			t.Fatalf("include_usage not forced upstream: %s", rq.Body)
		}
	}
}

// T-GW-03: Router mid-stream error frame becomes a platform error frame with
// request_id, then the connection closes without [DONE]; metering is recorded
// as interrupted/estimated.
func TestHTTP_StreamMidErrorFrame(t *testing.T) {
	routerURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioStreamMidErrorFrame})
	e := startFullServer(t, withRouter(routerURL))

	resp := e.do(http.MethodPost, "/v1/chat/completions", streamChatBody("gpt-x", nil), authHeader(e.key))
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.StatusCode, body)
	}
	reqID := resp.Header.Get("x-request-id")
	frames := parseSSEFrames(t, body)
	if len(frames) < 2 {
		t.Fatalf("frames = %v", frames)
	}
	last := frames[len(frames)-1]
	if last == "[DONE]" {
		t.Fatalf("unexpected [DONE] after mid-stream error: %s", body)
	}
	for _, f := range frames {
		if f == "[DONE]" {
			t.Fatalf("[DONE] sent after mid-stream error: %s", body)
		}
	}
	var env errBody
	decodeJSON(t, []byte(last), &env)
	if env.Error.Code != "upstream_error" || env.Error.RequestID == nil || *env.Error.RequestID != reqID {
		t.Fatalf("error frame = %s", last)
	}
	if env.Error.Message == "" || strings.Contains(env.Error.Message, "upstream stream failed") {
		t.Fatalf("error message leaked or empty: %q", env.Error.Message)
	}
	// Earlier delta frame forwarded.
	if !strings.Contains(frames[0], `"content":"Hello"`) && !strings.Contains(frames[0], `"role":"assistant"`) {
		t.Fatalf("first frame = %q", frames[0])
	}

	ev := waitEvent(t, e, reqID)
	cr := ev.CallRecord
	if !cr.Stream || !cr.Metered || cr.HTTPStatus != 200 || cr.TTFTMs == nil {
		t.Fatalf("call record = %+v", cr)
	}
	if cr.ErrorCode == nil || *cr.ErrorCode != "upstream_error" {
		t.Fatalf("error code = %v", cr.ErrorCode)
	}
	// Whitelisted + scrubbed upstream error summary (T-AUD-10).
	if len(cr.UpstreamError) == 0 || !strings.Contains(string(cr.UpstreamError), `"code":"upstream_error"`) {
		t.Fatalf("upstream_error summary = %s", cr.UpstreamError)
	}
	if ev.UsageEvent == nil || ev.UsageEvent.Status != metering.StatusInterrupted || !ev.UsageEvent.Estimated || ev.UsageEvent.TotalTokens <= 0 {
		t.Fatalf("usage event = %+v", ev.UsageEvent)
	}
	if cr.UsageNote == nil || *cr.UsageNote != metering.NoteUsageMissingInterrupted {
		t.Fatalf("usage note = %v", cr.UsageNote)
	}
}

// T-GW-03: upstream abrupt close without an error frame yields a platform
// upstream_error frame and no [DONE].
func TestHTTP_StreamAbruptClose(t *testing.T) {
	routerURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioStreamAbruptClose})
	e := startFullServer(t, withRouter(routerURL))

	resp := e.do(http.MethodPost, "/v1/chat/completions", streamChatBody("gpt-x", nil), authHeader(e.key))
	body := readBody(t, resp)
	reqID := resp.Header.Get("x-request-id")
	frames := parseSSEFrames(t, body)
	last := frames[len(frames)-1]
	if last == "[DONE]" {
		t.Fatalf("abrupt close produced [DONE]: %s", body)
	}
	var env errBody
	decodeJSON(t, []byte(last), &env)
	if env.Error.Code != "upstream_error" || env.Error.RequestID == nil || *env.Error.RequestID != reqID {
		t.Fatalf("error frame = %s", last)
	}
	ev := waitEvent(t, e, reqID)
	if ev.UsageEvent == nil || ev.UsageEvent.Status != metering.StatusInterrupted {
		t.Fatalf("usage event = %+v", ev.UsageEvent)
	}
}

// T-GW-03 / T-GW-04: inter-frame idle timeout yields an upstream_timeout error
// frame (no [DONE]) and interrupted metering.
func TestHTTP_StreamIdleTimeout(t *testing.T) {
	routerURL, _ := startFakeRouter(t, fakerouter.Options{
		Scenario: fakerouter.ScenarioIdleBetweenChunks, Delay: 2 * time.Second,
		Chunks: []string{"", "Hello"},
	})
	e := startFullServer(t, withRouter(routerURL), func(c *config.Config, _ *fullEnv) {
		c.Router.StreamIdleTimeout = 150 * time.Millisecond
		c.Router.StreamFirstByteTimeout = 2 * time.Second
	})

	resp := e.do(http.MethodPost, "/v1/chat/completions", streamChatBody("gpt-x", nil), authHeader(e.key))
	body := readBody(t, resp)
	reqID := resp.Header.Get("x-request-id")
	frames := parseSSEFrames(t, body)
	last := frames[len(frames)-1]
	if last == "[DONE]" {
		t.Fatalf("idle timeout produced [DONE]: %s", body)
	}
	var env errBody
	decodeJSON(t, []byte(last), &env)
	if env.Error.Code != "upstream_timeout" || env.Error.RequestID == nil || *env.Error.RequestID != reqID {
		t.Fatalf("error frame = %s", last)
	}
	ev := waitEvent(t, e, reqID)
	if ev.UsageEvent == nil || ev.UsageEvent.Status != metering.StatusInterrupted {
		t.Fatalf("usage event = %+v", ev.UsageEvent)
	}
	if ev.CallRecord.ErrorCode == nil || *ev.CallRecord.ErrorCode != "upstream_timeout" {
		t.Fatalf("error code = %v", ev.CallRecord.ErrorCode)
	}
	// The lease was released: no concurrency slot is left held.
	v, err := e.rds.DoCtx(t.Context(), "ZCARD", "rl:conc:"+e.projID)
	if err != nil {
		t.Fatalf("ZCARD: %v", err)
	}
	if n, _ := v.(int64); n != 0 {
		t.Fatalf("concurrency slots still held: %v", v)
	}
}

// T-GW-04: stream first-byte timeout maps to 504 upstream_timeout before SSE
// headers are sent.
func TestHTTP_StreamFirstByteTimeout(t *testing.T) {
	routerURL, _ := startFakeRouter(t, fakerouter.Options{
		Scenario: fakerouter.ScenarioSlowFirstByte, Delay: 2 * time.Second,
	})
	e := startFullServer(t, withRouter(routerURL), func(c *config.Config, _ *fullEnv) {
		c.Router.StreamFirstByteTimeout = 150 * time.Millisecond
	})
	resp := e.do(http.MethodPost, "/v1/chat/completions", streamChatBody("gpt-x", nil), authHeader(e.key))
	body := readBody(t, resp)
	env := decodeErr(t, body).Error
	if resp.StatusCode != http.StatusGatewayTimeout || env.Code != "upstream_timeout" {
		t.Fatalf("status = %d body = %s", resp.StatusCode, body)
	}
}

// T-GW-04: total stream timeout terminates a long stream with an
// upstream_timeout error frame.
func TestHTTP_StreamTotalTimeout(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fl, _ := w.(http.Flusher)
		for i := 0; i < 100; i++ {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(15 * time.Millisecond):
			}
			_, _ = io.WriteString(w, `data: {"id":"c","choices":[{"delta":{"content":"x"}}]}`+"\n\n")
			if fl != nil {
				fl.Flush()
			}
		}
	}))
	defer ts.Close()
	e := startFullServer(t, withRouter(ts.URL), func(c *config.Config, _ *fullEnv) {
		c.Router.StreamTotalTimeout = 300 * time.Millisecond
		c.Router.StreamIdleTimeout = 2 * time.Second
		c.Router.StreamFirstByteTimeout = 2 * time.Second
	})
	resp := e.do(http.MethodPost, "/v1/chat/completions", streamChatBody("gpt-x", nil), authHeader(e.key))
	body := readBody(t, resp)
	frames := parseSSEFrames(t, body)
	last := frames[len(frames)-1]
	var env errBody
	decodeJSON(t, []byte(last), &env)
	if env.Error.Code != "upstream_timeout" {
		t.Fatalf("last frame = %s body = %s", last, body)
	}
}

// T-GW-03: when the client disconnects mid-stream the upstream request is
// cancelled and metering records an interrupted usage event.
func TestHTTP_StreamClientDisconnect(t *testing.T) {
	upstreamCancelled := make(chan struct{}, 1)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fl, _ := w.(http.Flusher)
		_, _ = io.WriteString(w, `data: {"id":"c","choices":[{"delta":{"content":"Hello"}}]}`+"\n\n")
		if fl != nil {
			fl.Flush()
		}
		select {
		case <-r.Context().Done():
			upstreamCancelled <- struct{}{}
		case <-time.After(5 * time.Second):
		}
	}))
	defer ts.Close()
	e := startFullServer(t, withRouter(ts.URL), func(c *config.Config, _ *fullEnv) {
		c.Router.StreamIdleTimeout = 5 * time.Second
		c.Router.StreamTotalTimeout = 10 * time.Second
	})

	req, err := http.NewRequest(http.MethodPost, e.base+"/v1/chat/completions", strings.NewReader(mustJSON(t, streamChatBody("gpt-x", nil))))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+e.key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	reqID := resp.Header.Get("x-request-id")
	// Read the first frame then close the connection.
	buf := make([]byte, 256)
	_, _ = resp.Body.Read(buf)
	_ = resp.Body.Close()

	select {
	case <-upstreamCancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("upstream request was not cancelled after client disconnect")
	}
	ev := waitEvent(t, e, reqID)
	if !ev.CallRecord.Stream || !ev.CallRecord.Metered || ev.CallRecord.HTTPStatus != 200 {
		t.Fatalf("call record = %+v", ev.CallRecord)
	}
	if ev.UsageEvent == nil || ev.UsageEvent.Status != metering.StatusInterrupted || !ev.UsageEvent.Estimated {
		t.Fatalf("usage event = %+v", ev.UsageEvent)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// T-GW-02 (fakerouter scenario stream_ok_no_usage): a successful stream
// without upstream usage still terminates with [DONE]; metering estimates
// usage (estimated=true + usage_note) and status success.
func TestHTTP_StreamOKNoUsageChunk(t *testing.T) {
	routerURL, _ := startFakeRouter(t, fakerouter.Options{
		Scenario: fakerouter.ScenarioStreamOKNoUsage, Chunks: []string{"", "Hello", " world"},
	})
	e := startFullServer(t, withRouter(routerURL))
	resp := e.do(http.MethodPost, "/v1/chat/completions", streamChatBody("gpt-x", nil), authHeader(e.key))
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.StatusCode, body)
	}
	frames := parseSSEFrames(t, body)
	if frames[len(frames)-1] != "[DONE]" {
		t.Fatalf("last frame = %q", frames[len(frames)-1])
	}
	ev := waitEvent(t, e, resp.Header.Get("x-request-id"))
	if ev.UsageEvent == nil || ev.UsageEvent.Status != metering.StatusSuccess || !ev.UsageEvent.Estimated || ev.UsageEvent.TotalTokens <= 0 {
		t.Fatalf("usage event = %+v", ev.UsageEvent)
	}
	if ev.CallRecord.UsageNote == nil || *ev.CallRecord.UsageNote != metering.NoteUsageMissingInterrupted {
		t.Fatalf("usage note = %v", ev.CallRecord.UsageNote)
	}
	if ev.CallRecord.TTFTMs == nil {
		t.Fatal("ttft_ms not recorded")
	}
}

// T-GW-07 (fakerouter scenario hang_after_connect): the non-stream total
// timeout maps to 504 upstream_timeout.
func TestHTTP_NonStreamHangTimeout(t *testing.T) {
	routerURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioHangAfterConnect})
	e := startFullServer(t, withRouter(routerURL), func(c *config.Config, _ *fullEnv) {
		c.Router.NonStreamTimeout = 150 * time.Millisecond
	})
	resp := e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(e.key))
	body := readBody(t, resp)
	env := decodeErr(t, body).Error
	if resp.StatusCode != http.StatusGatewayTimeout || env.Code != "upstream_timeout" {
		t.Fatalf("status = %d body = %s", resp.StatusCode, body)
	}
}

// T-GW-07 (fakerouter scenario connection_refused): an in-process reset maps
// to 502 upstream_error after the retry is exhausted.
func TestHTTP_ConnectionResetMapsTo502(t *testing.T) {
	routerURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioConnectionRefused})
	e := startFullServer(t, withRouter(routerURL))
	resp := e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(e.key))
	body := readBody(t, resp)
	env := decodeErr(t, body).Error
	if resp.StatusCode != http.StatusBadGateway || env.Code != "upstream_error" {
		t.Fatalf("status = %d body = %s", resp.StatusCode, body)
	}
}

// T-GW-05: a stream that fails after the upstream response started (abrupt
// close) is never retried on another instance.
func TestHTTP_StreamAbruptCloseNotRetried(t *testing.T) {
	var hits atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `data: {"id":"c","choices":[{"delta":{"content":"Hi"}}]}`+"\n\n")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		if hj, ok := w.(http.Hijacker); ok {
			if conn, _, err := hj.Hijack(); err == nil {
				_ = conn.Close()
			}
		}
	}))
	defer ts.Close()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(100)
	}))
	defer other.Close()
	e := startFullServer(t, func(c *config.Config, _ *fullEnv) {
		c.Router.Endpoints = []string{ts.URL, other.URL}
	})
	resp := e.do(http.MethodPost, "/v1/chat/completions", streamChatBody("gpt-x", nil), authHeader(e.key))
	body := readBody(t, resp)
	frames := parseSSEFrames(t, body)
	var env errBody
	decodeJSON(t, []byte(frames[len(frames)-1]), &env)
	if env.Error.Code != "upstream_error" && env.Error.Code != "upstream_timeout" {
		t.Fatalf("last frame = %s", frames[len(frames)-1])
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("hits = %d, want 1 (no retry after response started)", got)
	}
}
