package proxy_test

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/gateway/internal/config"
	"github.com/poorCode/sass-platform/backend/gateway/internal/proxy"
	"github.com/poorCode/sass-platform/backend/internal/metering"
)

func chatInput(model string) []byte {
	b, _ := json.Marshal(map[string]any{
		"model":    model,
		"messages": []map[string]any{{"role": "user", "content": "Hello there, how are you doing today?"}},
	})
	return b
}

func newForwarder(t *testing.T, endpoint string, timeout time.Duration) *proxy.Forwarder {
	t.Helper()
	if timeout == 0 {
		timeout = 5 * time.Second
	}
	return proxy.NewForwarder(config.RouterConf{
		Endpoints:        []string{endpoint},
		ServiceToken:     "svc-token",
		TokenHeader:      "X-Platform-Service-Token",
		ConnectTimeout:   5 * time.Second,
		NonStreamTimeout: timeout,
	}, nil)
}

// T-GW-09: Forward rewrites model, strips nothing else, sends the internal
// token, x-request-id and traceparent, and returns upstream usage.
func TestForward_ChatHappyPath(t *testing.T) {
	t.Parallel()
	var got *http.Request
	var gotBody []byte
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(context.Background())
		gotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("x-request-id", "up_123")
		_, _ = w.Write([]byte(`{"id":"c1","object":"chat.completion","model":"openai/gpt-x","choices":[{"message":{"content":"Hi"}}],"usage":{"prompt_tokens":7,"completion_tokens":3,"total_tokens":10}}`))
	}))
	defer ts.Close()

	f := newForwarder(t, ts.URL, 0)
	res, appErr := f.Forward(context.Background(), proxy.ForwardInput{
		RequestID:     "req_abc",
		Traceparent:   "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
		Path:          "/v1/chat/completions",
		Body:          chatInput("gpt-x"),
		RouterModelID: "openai/gpt-x",
		ModelName:     "gpt-x",
		Kind:          proxy.KindChat,
	})
	if appErr != nil {
		t.Fatalf("Forward: %v", appErr)
	}
	if res.StatusCode != 200 || res.UpstreamRequestID != "up_123" {
		t.Fatalf("result = %+v", res)
	}
	if res.Usage == nil || res.Usage.TotalTokens != 10 || res.Estimated {
		t.Fatalf("usage = %+v estimated=%v", res.Usage, res.Estimated)
	}
	if res.UsageNote != "" {
		t.Fatalf("usage note = %q", res.UsageNote)
	}
	if got.URL.Path != "/v1/chat/completions" || got.Method != http.MethodPost {
		t.Fatalf("upstream saw %s %s", got.Method, got.URL.Path)
	}
	if got.Header.Get("X-Platform-Service-Token") != "svc-token" {
		t.Fatalf("service token = %q", got.Header.Get("X-Platform-Service-Token"))
	}
	if got.Header.Get("Authorization") != "" {
		t.Fatalf("Authorization leaked: %q", got.Header.Get("Authorization"))
	}
	if got.Header.Get("x-request-id") != "req_abc" || got.Header.Get("traceparent") != "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01" {
		t.Fatalf("headers = %v", got.Header)
	}
	var body map[string]any
	if err := json.Unmarshal(gotBody, &body); err != nil {
		t.Fatal(err)
	}
	if body["model"] != "openai/gpt-x" {
		t.Fatalf("forwarded model = %v", body["model"])
	}
	// Response body passes through unchanged when usage is present.
	if !strings.Contains(string(res.Body), `"total_tokens":10`) {
		t.Fatalf("body = %s", res.Body)
	}
}

// T-GW-10: chat response without usage is backfilled by the estimator.
func TestForward_ChatUsageBackfill(t *testing.T) {
	t.Parallel()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"c1","object":"chat.completion","choices":[{"message":{"role":"assistant","content":"Hello assistant reply"}}]}`))
	}))
	defer ts.Close()
	f := newForwarder(t, ts.URL, 0)
	res, appErr := f.Forward(context.Background(), proxy.ForwardInput{
		RequestID: "req_1", Path: "/v1/chat/completions", Body: chatInput("unknown-model"),
		RouterModelID: "router/unknown", ModelName: "unknown-model", Kind: proxy.KindChat,
	})
	if appErr != nil {
		t.Fatalf("Forward: %v", appErr)
	}
	if !res.Estimated || res.UsageNote != metering.NoteUsageMissingInterrupted {
		t.Fatalf("estimated=%v note=%q", res.Estimated, res.UsageNote)
	}
	if res.Usage.PromptTokens <= 0 || res.Usage.CompletionTokens <= 0 || res.Usage.TotalTokens != res.Usage.PromptTokens+res.Usage.CompletionTokens {
		t.Fatalf("usage = %+v", res.Usage)
	}
	var body struct {
		Usage *struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
			TotalTokens      int `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(res.Body, &body); err != nil {
		t.Fatal(err)
	}
	if body.Usage == nil || body.Usage.TotalTokens != res.Usage.TotalTokens {
		t.Fatalf("backfilled body = %s", res.Body)
	}
}

// T-GW-10: chat response with zero usage is treated as missing.
func TestForward_ChatZeroUsageTreatedAsMissing(t *testing.T) {
	t.Parallel()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":"c1","choices":[{"message":{"content":"abc"}}],"usage":{"prompt_tokens":0,"completion_tokens":0,"total_tokens":0}}`))
	}))
	defer ts.Close()
	f := newForwarder(t, ts.URL, 0)
	res, appErr := f.Forward(context.Background(), proxy.ForwardInput{
		RequestID: "req_1", Path: "/v1/chat/completions", Body: chatInput("unknown-model"),
		RouterModelID: "r", ModelName: "unknown-model", Kind: proxy.KindChat,
	})
	if appErr != nil {
		t.Fatalf("Forward: %v", appErr)
	}
	if !res.Estimated || res.Usage.TotalTokens == 0 {
		t.Fatalf("zero usage not backfilled: %+v", res.Usage)
	}
}

// T-GW-10: embeddings without usage are backfilled from the input string, and
// with usage pass through; array input and multi-part content are handled.
func TestForward_EmbeddingsUsage(t *testing.T) {
	t.Parallel()
	var respBody = `{"object":"list","data":[],"usage":{"prompt_tokens":2,"total_tokens":2}}`
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(respBody))
	}))
	defer ts.Close()
	f := newForwarder(t, ts.URL, 0)

	// Upstream usage present.
	res, appErr := f.Forward(context.Background(), proxy.ForwardInput{
		RequestID: "req_1", Path: "/v1/embeddings", Body: []byte(`{"model":"embed-x","input":"hello"}`),
		RouterModelID: "internal/embed-x", ModelName: "embed-x", Kind: proxy.KindEmbeddings,
	})
	if appErr != nil || res.Estimated || res.Usage.PromptTokens != 2 {
		t.Fatalf("res=%+v err=%v", res, appErr)
	}

	// Upstream usage missing.
	respBody = `{"object":"list","data":[]}`
	res, appErr = f.Forward(context.Background(), proxy.ForwardInput{
		RequestID: "req_2", Path: "/v1/embeddings", Body: []byte(`{"model":"embed-x","input":["a","b"]}`),
		RouterModelID: "internal/embed-x", ModelName: "embed-x", Kind: proxy.KindEmbeddings,
	})
	if appErr != nil {
		t.Fatalf("Forward: %v", appErr)
	}
	if !res.Estimated || res.UsageNote != metering.NoteUsageMissingInterrupted || res.Usage.PromptTokens == 0 || res.Usage.PromptTokens != res.Usage.TotalTokens {
		t.Fatalf("usage = %+v estimated=%v", res.Usage, res.Estimated)
	}
	if !strings.Contains(string(res.Body), `"usage"`) {
		t.Fatalf("usage not written into body: %s", res.Body)
	}
}

// Error mapping and transport failures.
func TestForward_ErrorsAndRoundRobin(t *testing.T) {
	t.Parallel()

	t.Run("upstream 400 maps", func(t *testing.T) {
		t.Parallel()
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":{"code":"some_vendor_error","param":"temperature"}}`))
		}))
		defer ts.Close()
		f := newForwarder(t, ts.URL, 0)
		res, appErr := f.Forward(context.Background(), proxy.ForwardInput{
			RequestID: "req_1", Path: "/v1/chat/completions", Body: chatInput("gpt-x"), RouterModelID: "r", ModelName: "gpt-x", Kind: proxy.KindChat,
		})
		if appErr == nil || appErr.Status != 400 || appErr.Code != "invalid_request" {
			t.Fatalf("err = %v (res=%+v)", appErr, res)
		}
	})

	t.Run("connection refused maps to 502", func(t *testing.T) {
		t.Parallel()
		l := httptest.NewServer(http.NotFoundHandler())
		addr := l.URL
		l.Close()
		f := newForwarder(t, addr, 0)
		_, appErr := f.Forward(context.Background(), proxy.ForwardInput{
			RequestID: "req_1", Path: "/v1/chat/completions", Body: chatInput("gpt-x"), RouterModelID: "r", ModelName: "gpt-x", Kind: proxy.KindChat,
		})
		if appErr == nil || appErr.Status != 502 || appErr.Code != "upstream_error" {
			t.Fatalf("err = %v", appErr)
		}
	})

	t.Run("timeout maps to 504", func(t *testing.T) {
		t.Parallel()
		block := make(chan struct{})
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			<-block
		}))
		// LIFO: close(block) runs before ts.Close() so the blocked handler
		// returns and Close does not wait for it.
		defer ts.Close()
		defer close(block)
		f := newForwarder(t, ts.URL, 100*time.Millisecond)
		_, appErr := f.Forward(context.Background(), proxy.ForwardInput{
			RequestID: "req_1", Path: "/v1/chat/completions", Body: chatInput("gpt-x"), RouterModelID: "r", ModelName: "gpt-x", Kind: proxy.KindChat,
		})
		if appErr == nil || appErr.Status != 504 || appErr.Code != "upstream_timeout" {
			t.Fatalf("err = %v", appErr)
		}
	})

	t.Run("no endpoints → 503", func(t *testing.T) {
		t.Parallel()
		f := proxy.NewForwarder(config.RouterConf{}, nil)
		_, appErr := f.Forward(context.Background(), proxy.ForwardInput{
			RequestID: "req_1", Path: "/v1/chat/completions", Body: chatInput("gpt-x"), RouterModelID: "r", ModelName: "gpt-x", Kind: proxy.KindChat,
		})
		if appErr == nil || appErr.Code != "service_unavailable" {
			t.Fatalf("err = %v", appErr)
		}
	})

	t.Run("round robin alternates endpoints", func(t *testing.T) {
		t.Parallel()
		var hits []string
		mk := func(name string) *httptest.Server {
			return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits = append(hits, name)
				_, _ = w.Write([]byte(`{"choices":[],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
			}))
		}
		a, b := mk("a"), mk("b")
		defer a.Close()
		defer b.Close()
		f := proxy.NewForwarder(config.RouterConf{Endpoints: []string{a.URL, b.URL}, NonStreamTimeout: 5 * time.Second, ConnectTimeout: 5 * time.Second}, nil)
		for i := 0; i < 4; i++ {
			if _, appErr := f.Forward(context.Background(), proxy.ForwardInput{
				RequestID: "req_r", Path: "/v1/chat/completions", Body: chatInput("gpt-x"), RouterModelID: "r", ModelName: "gpt-x", Kind: proxy.KindChat,
			}); appErr != nil {
				t.Fatalf("Forward %d: %v", i, appErr)
			}
		}
		if len(hits) != 4 || hits[0] == hits[1] || hits[0] != hits[2] || hits[1] != hits[3] {
			t.Fatalf("hits = %v, want alternating", hits)
		}
	})

	t.Run("invalid body fails rewrite", func(t *testing.T) {
		t.Parallel()
		ts := httptest.NewServer(http.NotFoundHandler())
		defer ts.Close()
		f := newForwarder(t, ts.URL, 0)
		_, appErr := f.Forward(context.Background(), proxy.ForwardInput{
			RequestID: "req_1", Path: "/v1/chat/completions", Body: []byte("not json"), RouterModelID: "r", ModelName: "gpt-x", Kind: proxy.KindChat,
		})
		if appErr == nil || appErr.Code != "internal_error" {
			t.Fatalf("err = %v", appErr)
		}
	})
}

// RewriteModel preserves all fields other than model (T-GW-09).
func TestRewriteModel(t *testing.T) {
	t.Parallel()
	in := []byte(`{"model":"gpt-x","messages":[{"role":"user","content":"hi"}],"n":1,"tools":[{"type":"function"}]}`)
	out, err := proxy.RewriteModel(in, "openai/gpt-x")
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if string(got["model"]) != `"openai/gpt-x"` {
		t.Fatalf("model = %s", got["model"])
	}
	if string(got["n"]) != `1` || string(got["tools"]) != `[{"type":"function"}]` || string(got["messages"]) != `[{"role":"user","content":"hi"}]` {
		t.Fatalf("other fields changed: %s", out)
	}
	if _, err := proxy.RewriteModel([]byte("bad"), "x"); err == nil {
		t.Fatal("expected error for invalid JSON")
	}
}

// InputText extracts chat message content (string, multi-part, fallback) and
// embeddings input (string, array, fallback).
func TestInputText(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		kind proxy.RequestKind
		body string
		want string
	}{
		{"chat string", proxy.KindChat, `{"messages":[{"role":"user","content":"hello"}]}`, "hello"},
		{"chat multipart", proxy.KindChat, `{"messages":[{"role":"user","content":[{"type":"text","text":"a"},{"type":"text","text":"b"}]}]}`, "ab"},
		{"chat no messages falls back", proxy.KindChat, `{"foo":1}`, `{"foo":1}`},
		{"embeddings string", proxy.KindEmbeddings, `{"input":"hello"}`, "hello"},
		{"embeddings array", proxy.KindEmbeddings, `{"input":["a","b"]}`, "a\nb"},
		{"embeddings tokens fallback", proxy.KindEmbeddings, `{"input":[1,2,3]}`, `{"input":[1,2,3]}`},
	}
	for _, tc := range cases {
		if got := string(proxy.InputText(tc.kind, []byte(tc.body))); got != tc.want {
			t.Errorf("%s: InputText = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// Manual end-to-end through the configured URL query ensures url building
// handles trailing slashes.
func TestForward_TrailingSlashEndpoint(t *testing.T) {
	t.Parallel()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embeddings" {
			t.Errorf("path = %q", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"usage":{"prompt_tokens":1,"total_tokens":1}}`))
	}))
	defer ts.Close()
	u, _ := url.Parse(ts.URL)
	f := newForwarder(t, u.String()+"/", 0)
	if _, appErr := f.Forward(context.Background(), proxy.ForwardInput{
		RequestID: "req_1", Path: "/v1/embeddings", Body: []byte(`{"model":"embed-x","input":"x"}`),
		RouterModelID: "r", ModelName: "embed-x", Kind: proxy.KindEmbeddings,
	}); appErr != nil {
		t.Fatalf("Forward: %v", appErr)
	}
}

// T-GW-02: RewriteStreamBody forces stream_options.include_usage: true while
// preserving client-set stream_options keys and all other fields verbatim.
func TestRewriteStreamBody(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, body, wantInclude, wantReasoning string
	}{
		{"injects when absent", `{"model":"gpt-x","stream":true,"messages":[{"role":"user","content":"hi"}]}`, "true", ""},
		{"preserves true and sibling options", `{"model":"gpt-x","stream":true,"stream_options":{"include_usage":true,"other":1}}`, "true", "1"},
		{"overrides explicit false", `{"model":"gpt-x","stream":true,"stream_options":{"include_usage":false}}`, "true", ""},
		{"replaces malformed stream_options", `{"model":"gpt-x","stream":true,"stream_options":"bad"}`, "true", ""},
	}
	for _, tc := range cases {
		out, err := proxy.RewriteStreamBody([]byte(tc.body), "openai/gpt-x")
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		var got map[string]json.RawMessage
		if err := json.Unmarshal(out, &got); err != nil {
			t.Fatal(err)
		}
		if string(got["model"]) != `"openai/gpt-x"` {
			t.Fatalf("%s: model = %s", tc.name, got["model"])
		}
		var opts map[string]json.RawMessage
		if err := json.Unmarshal(got["stream_options"], &opts); err != nil {
			t.Fatalf("%s: stream_options = %s", tc.name, got["stream_options"])
		}
		if string(opts["include_usage"]) != tc.wantInclude {
			t.Fatalf("%s: include_usage = %s", tc.name, opts["include_usage"])
		}
		if tc.wantReasoning != "" && string(opts["other"]) != tc.wantReasoning {
			t.Fatalf("%s: sibling option lost: %s", tc.name, got["stream_options"])
		}
	}
}

// T-GW-05: a transport failure before any response byte retries once on another
// instance with the same x-request-id; a response (even 5xx) is never retried.
func TestForward_RetryBeforeResponseOnly(t *testing.T) {
	t.Parallel()

	t.Run("connection refused retried on another instance", func(t *testing.T) {
		t.Parallel()
		bad, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		badAddr := "http://" + bad.Addr().String()
		_ = bad.Close()
		var ids []string
		good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ids = append(ids, r.Header.Get("x-request-id"))
			_, _ = w.Write([]byte(`{"choices":[],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
		}))
		defer good.Close()
		f := proxy.NewForwarder(config.RouterConf{Endpoints: []string{badAddr, good.URL}, NonStreamTimeout: 5 * time.Second, ConnectTimeout: 5 * time.Second}, nil)
		res, appErr := f.Forward(context.Background(), proxy.ForwardInput{
			RequestID: "req_retry", Path: "/v1/chat/completions", Body: chatInput("gpt-x"), RouterModelID: "r", ModelName: "gpt-x", Kind: proxy.KindChat,
		})
		if appErr != nil {
			t.Fatalf("Forward: %v", appErr)
		}
		if res.Usage == nil || res.Usage.TotalTokens != 2 {
			t.Fatalf("res = %+v", res)
		}
		if len(ids) != 1 || ids[0] != "req_retry" {
			t.Fatalf("good instance ids = %v", ids)
		}

		// Both instances refused: exactly one retry (2 attempts), 502.
		bad2, _ := net.Listen("tcp", "127.0.0.1:0")
		bad2Addr := "http://" + bad2.Addr().String()
		_ = bad2.Close()
		f2 := proxy.NewForwarder(config.RouterConf{Endpoints: []string{badAddr, bad2Addr}, NonStreamTimeout: 5 * time.Second, ConnectTimeout: 5 * time.Second}, nil)
		_, appErr = f2.Forward(context.Background(), proxy.ForwardInput{
			RequestID: "req_retry2", Path: "/v1/chat/completions", Body: chatInput("gpt-x"), RouterModelID: "r", ModelName: "gpt-x", Kind: proxy.KindChat,
		})
		if appErr == nil || appErr.Status != 502 || appErr.Code != "upstream_error" {
			t.Fatalf("both refused err = %v", appErr)
		}
	})

	t.Run("5xx response is not retried", func(t *testing.T) {
		t.Parallel()
		var hits atomic.Int32
		bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.WriteHeader(500)
			_, _ = w.Write([]byte(`{"error":{"message":"boom"}}`))
		}))
		defer bad.Close()
		good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(10)
			_, _ = w.Write([]byte(`{"choices":[],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
		}))
		defer good.Close()
		f := proxy.NewForwarder(config.RouterConf{Endpoints: []string{bad.URL, good.URL}, NonStreamTimeout: 5 * time.Second, ConnectTimeout: 5 * time.Second}, nil)
		_, appErr := f.Forward(context.Background(), proxy.ForwardInput{
			RequestID: "req_nr", Path: "/v1/chat/completions", Body: chatInput("gpt-x"), RouterModelID: "r", ModelName: "gpt-x", Kind: proxy.KindChat,
		})
		// Round-robin starts at bad.URL; 500 must map to 502 without touching good.
		if appErr == nil || appErr.Status != 502 {
			t.Fatalf("err = %v", appErr)
		}
		if hits.Load() != 1 {
			t.Fatalf("hits = %d, want 1", hits.Load())
		}
	})

	t.Run("first-byte timeout not retried", func(t *testing.T) {
		t.Parallel()
		var hits atomic.Int32
		received := make(chan struct{}, 1)
		slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			select {
			case received <- struct{}{}:
			default:
			}
			select {
			case <-time.After(500 * time.Millisecond):
			case <-r.Context().Done():
			}
		}))
		defer slow.Close()
		good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(10)
		}))
		defer good.Close()
		f := proxy.NewForwarder(config.RouterConf{
			Endpoints: []string{slow.URL, good.URL}, StreamFirstByteTimeout: 150 * time.Millisecond,
			StreamTotalTimeout: 5 * time.Second, MaxRetries: 1, ConnectTimeout: 5 * time.Second,
		}, nil)
		_, appErr := f.ForwardStream(context.Background(), proxy.StreamInput{
			RequestID: "req_fb", Path: "/v1/chat/completions", Body: []byte(`{"model":"gpt-x","stream":true}`), RouterModelID: "r",
		})
		if appErr == nil || appErr.Status != 504 || appErr.Code != "upstream_timeout" {
			t.Fatalf("err = %v", appErr)
		}
		select {
		case <-received:
		case <-time.After(2 * time.Second):
			t.Fatal("slow instance never received the request")
		}
		// Give a (wrong) retry a moment to show up, then assert the healthy
		// instance was never called.
		time.Sleep(50 * time.Millisecond)
		if hits.Load() != 1 {
			t.Fatalf("hits = %d, want 1 (no retry after first-byte timeout)", hits.Load())
		}
	})
}

// T-GW-05: streaming transport failure before response bytes retries on a
// healthy instance.
func TestForwardStream_RetryAndForcedUsage(t *testing.T) {
	t.Parallel()
	bad, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	badAddr := "http://" + bad.Addr().String()
	_ = bad.Close()
	var gotBody []byte
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: {\"choices\":[]}\n\ndata: [DONE]\n\n"))
	}))
	defer good.Close()
	f := proxy.NewForwarder(config.RouterConf{Endpoints: []string{badAddr, good.URL}, StreamFirstByteTimeout: 5 * time.Second, ConnectTimeout: 5 * time.Second}, nil)
	res, appErr := f.ForwardStream(context.Background(), proxy.StreamInput{
		RequestID: "req_s", Path: "/v1/chat/completions", Body: []byte(`{"model":"gpt-x","stream":true}`), RouterModelID: "openai/gpt-x",
	})
	if appErr != nil {
		t.Fatalf("ForwardStream: %v", appErr)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || res.Body == nil {
		t.Fatalf("res = %+v", res)
	}
	raw, _ := io.ReadAll(res.Body)
	if !strings.Contains(string(raw), "[DONE]") {
		t.Fatalf("body = %q", raw)
	}
	var fwd map[string]any
	if err := json.Unmarshal(gotBody, &fwd); err != nil {
		t.Fatalf("forwarded body: %v", err)
	}
	opts, _ := fwd["stream_options"].(map[string]any)
	if opts["include_usage"] != true || fwd["model"] != "openai/gpt-x" {
		t.Fatalf("forwarded = %s", gotBody)
	}
}

// T-GW-06: per-instance circuit breaker fast-fails with 503 service_unavailable
// + Retry-After: 1 + x-should-retry: true, and skips the open instance to use
// a healthy one.
func TestForward_Breaker(t *testing.T) {
	t.Parallel()

	t.Run("all instances failing open the breaker to 503", func(t *testing.T) {
		t.Parallel()
		bad, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		badAddr := "http://" + bad.Addr().String()
		_ = bad.Close()
		// Single endpoint: each call fails 502 (refused) and rejects the breaker.
		// Retry is disabled so the same instance's breaker records failures fast.
		f := proxy.NewForwarder(config.RouterConf{Endpoints: []string{badAddr}, MaxRetries: 1, ConnectTimeout: 5 * time.Second}, nil)
		var sawUnavailable bool
		for i := 0; i < 200; i++ {
			_, appErr := f.Forward(context.Background(), proxy.ForwardInput{
				RequestID: "req_b", Path: "/v1/chat/completions", Body: chatInput("gpt-x"), RouterModelID: "r", ModelName: "gpt-x", Kind: proxy.KindChat,
			})
			if appErr != nil && appErr.Code == "service_unavailable" {
				if appErr.Status != 503 || appErr.RetryAfter != 1 || appErr.Headers["x-should-retry"] != "true" {
					t.Fatalf("unavailable error = %+v", appErr)
				}
				sawUnavailable = true
				break
			}
			time.Sleep(2 * time.Millisecond)
		}
		if !sawUnavailable {
			t.Fatal("breaker never opened for failing single instance")
		}
	})

	t.Run("open instance skipped when another is healthy", func(t *testing.T) {
		t.Parallel()
		bad, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		badAddr := "http://" + bad.Addr().String()
		_ = bad.Close()
		good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"choices":[],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
		}))
		defer good.Close()
		f := proxy.NewForwarder(config.RouterConf{Endpoints: []string{badAddr, good.URL}, NonStreamTimeout: 5 * time.Second, ConnectTimeout: 5 * time.Second}, nil)
		for i := 0; i < 20; i++ {
			if _, appErr := f.Forward(context.Background(), proxy.ForwardInput{
				RequestID: "req_b2", Path: "/v1/chat/completions", Body: chatInput("gpt-x"), RouterModelID: "r", ModelName: "gpt-x", Kind: proxy.KindChat,
			}); appErr != nil {
				t.Fatalf("iteration %d: %v", i, appErr)
			}
			time.Sleep(2 * time.Millisecond)
		}
	})
}

// T-GW-04: stream first-byte timeout yields 504 upstream_timeout.
func TestForwardStream_FirstByteTimeout(t *testing.T) {
	t.Parallel()
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(500 * time.Millisecond):
		case <-r.Context().Done():
		}
	}))
	defer slow.Close()
	f := proxy.NewForwarder(config.RouterConf{Endpoints: []string{slow.URL}, StreamFirstByteTimeout: 100 * time.Millisecond, ConnectTimeout: 5 * time.Second}, nil)
	_, appErr := f.ForwardStream(context.Background(), proxy.StreamInput{
		RequestID: "req_fb", Path: "/v1/chat/completions", Body: []byte(`{"model":"gpt-x","stream":true}`), RouterModelID: "r",
	})
	if appErr == nil || appErr.Status != 504 || appErr.Code != "upstream_timeout" {
		t.Fatalf("err = %v", appErr)
	}
}

// T-GW-07: ForwardStream maps non-2xx upstream statuses through the same table
// as non-stream calls (e.g. 429 → 503 with Retry-After passthrough, 504 →
// upstream_timeout), keeps upstream_request_id, and rejects malformed bodies.
func TestForwardStream_StatusMappingAndBadBody(t *testing.T) {
	t.Parallel()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("x-request-id", "up_s1")
		w.Header().Set("Retry-After", "3")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"rate limited","code":"rate_limit_exceeded"}}`))
	}))
	defer ts.Close()
	f := proxy.NewForwarder(config.RouterConf{Endpoints: []string{ts.URL}, ConnectTimeout: 5 * time.Second}, nil)
	res, appErr := f.ForwardStream(context.Background(), proxy.StreamInput{
		RequestID: "req_s", Path: "/v1/chat/completions", Body: []byte(`{"model":"gpt-x","stream":true}`), RouterModelID: "r",
	})
	if appErr == nil || appErr.Status != 503 || appErr.Code != "service_unavailable" || appErr.RetryAfter != 3 || appErr.Headers["x-should-retry"] != "true" {
		t.Fatalf("err = %+v", appErr)
	}
	if res == nil || res.UpstreamRequestID != "up_s1" {
		t.Fatalf("res = %+v", res)
	}
	if _, appErr := f.ForwardStream(context.Background(), proxy.StreamInput{
		RequestID: "req_bad", Path: "/v1/chat/completions", Body: []byte("not json"), RouterModelID: "r",
	}); appErr == nil || appErr.Code != "internal_error" {
		t.Fatalf("bad body err = %v", appErr)
	}
}
