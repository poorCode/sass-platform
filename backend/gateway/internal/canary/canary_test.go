package canary_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/gateway/internal/canary"
	"github.com/poorCode/sass-platform/backend/gateway/internal/config"
	"github.com/poorCode/sass-platform/backend/internal/reqid"
)

type fakeSet struct {
	members map[string]map[string]bool
	err     error
	calls   atomic.Int32
}

func (f *fakeSet) SismemberCtx(_ context.Context, key string, value any) (bool, error) {
	f.calls.Add(1)
	if f.err != nil {
		return false, f.err
	}
	s, v := value.(string)
	if !v {
		return false, nil
	}
	return f.members[key][s], nil
}

func TestShouldForward_OnlyStableGatewayWithListedProject(t *testing.T) {
	set := &fakeSet{members: map[string]map[string]bool{canary.SetKey: {"prj_in": true}}}
	stable := canary.New(config.CanaryConf{SetKey: canary.SetKey, Endpoints: []string{"http://canary:8080"}}, set)
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	if !stable.ShouldForward(r.Context(), r, "prj_in") {
		t.Fatal("listed project on stable gateway must forward")
	}
	if stable.ShouldForward(r.Context(), r, "prj_out") {
		t.Fatal("unlisted project must not forward")
	}
	if stable.ShouldForward(r.Context(), r, "") {
		t.Fatal("empty project must not forward")
	}
	// X-Canary-Hop prevents loops even if the set says yes.
	hopped := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	hopped.Header.Set(canary.HopHeader, "1")
	if stable.ShouldForward(hopped.Context(), hopped, "prj_in") {
		t.Fatal("a hopped request must never be forwarded again")
	}

	// The canary deployment (Mode=true) never forwards.
	canaryDeploy := canary.New(config.CanaryConf{Mode: true, SetKey: canary.SetKey, Endpoints: []string{"http://canary:8080"}}, set)
	if canaryDeploy.Enabled() || canaryDeploy.ShouldForward(r.Context(), r, "prj_in") {
		t.Fatal("canary deployment must never forward")
	}
	// No endpoints or no Redis disables the hop.
	if canary.New(config.CanaryConf{}, set).Enabled() {
		t.Fatal("no endpoints must disable the hop")
	}
	if canary.New(config.CanaryConf{Endpoints: []string{"http://canary:8080"}}, nil).Enabled() {
		t.Fatal("nil Redis must disable the hop")
	}
}

func TestShouldForward_RedisErrorFailsClosed(t *testing.T) {
	set := &fakeSet{err: errors.New("redis down")}
	f := canary.New(config.CanaryConf{Endpoints: []string{"http://canary:8080"}}, set)
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	if f.ShouldForward(r.Context(), r, "prj_in") {
		t.Fatal("a Redis error must fail closed to local handling")
	}
}

func TestForward_RelaysOriginalRequestWithHopHeaderAndPreservesRequestID(t *testing.T) {
	var got *http.Request
	var gotBody []byte
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(context.Background())
		gotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-Id", r.Header.Get("X-Request-Id"))
		w.Header().Set("X-Ratelimit-Limit-Requests", "10")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"from-canary"}`))
	}))
	defer ts.Close()

	set := &fakeSet{members: map[string]map[string]bool{canary.SetKey: {"prj_in": true}}}
	f := canary.New(config.CanaryConf{SetKey: canary.SetKey, Endpoints: []string{ts.URL}}, set)

	body := `{"model":"gpt-x","messages":[{"role":"user","content":"hi"}]}`
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions?trace=1", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer sk-test")
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Client-Request-Id", "client-1")
	rid := "req_01JZZZZZZZZZZZZZZZZZZZZZZZ"
	r = r.WithContext(reqid.WithContext(r.Context(), rid))

	rec := httptest.NewRecorder()
	if !f.Forward(rec, r) {
		t.Fatal("Forward returned false")
	}
	if rec.Code != http.StatusOK || rec.Body.String() != `{"id":"from-canary"}` {
		t.Fatalf("response = %d %q", rec.Code, rec.Body.String())
	}
	if got == nil {
		t.Fatal("canary never received the request")
	}
	if got.Method != http.MethodPost || got.URL.RequestURI() != "/v1/chat/completions?trace=1" {
		t.Fatalf("method/uri = %s %s", got.Method, got.URL.RequestURI())
	}
	if string(gotBody) != body {
		t.Fatalf("body = %q", gotBody)
	}
	if got.Header.Get(canary.HopHeader) != "1" {
		t.Fatalf("X-Canary-Hop = %q, want 1", got.Header.Get(canary.HopHeader))
	}
	if got.Header.Get("Authorization") != "Bearer sk-test" || got.Header.Get("X-Client-Request-Id") != "client-1" {
		t.Fatalf("original headers not relayed: %v", got.Header)
	}
	if got.Header.Get("X-Request-Id") != rid {
		t.Fatalf("propagated X-Request-Id = %q, want %q", got.Header.Get("X-Request-Id"), rid)
	}
	if rec.Header().Get("X-Ratelimit-Limit-Requests") != "10" || rec.Header().Get("X-Request-Id") != rid {
		t.Fatalf("response headers not relayed: %v", rec.Header())
	}
}

func TestForward_StreamFlushedChunkByChunk(t *testing.T) {
	release := make(chan struct{})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fl, _ := w.(http.Flusher)
		_, _ = w.Write([]byte("data: one\n\n"))
		fl.Flush()
		<-release
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
		fl.Flush()
	}))
	defer ts.Close()

	f := canary.New(config.CanaryConf{Endpoints: []string{ts.URL}}, &fakeSet{})
	rec := newLockedRecorder()
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-x","stream":true}`))

	done := make(chan bool, 1)
	go func() { done <- f.Forward(rec, r) }()

	// Wait until the first frame is visible before releasing the second: a
	// buffered relay would deadlock here.
	deadline := time.Now().Add(2 * time.Second)
	for !strings.Contains(rec.body(), "data: one") {
		if time.Now().After(deadline) {
			t.Fatal("first SSE frame was not flushed to the client")
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(release)
	if !<-done {
		t.Fatal("Forward returned false")
	}
	if !strings.Contains(rec.body(), "data: [DONE]") {
		t.Fatalf("body = %q", rec.body())
	}
	if rec.hdr().Get("Content-Type") != "text/event-stream" {
		t.Fatalf("Content-Type = %q", rec.hdr().Get("Content-Type"))
	}
}

// lockedRecorder is a concurrency-safe ResponseWriter/Flusher for the
// streaming relay test.
type lockedRecorder struct {
	mu   sync.Mutex
	code int
	h    http.Header
	buf  bytes.Buffer
}

func newLockedRecorder() *lockedRecorder { return &lockedRecorder{h: http.Header{}} }

func (r *lockedRecorder) Header() http.Header { return r.h }
func (r *lockedRecorder) WriteHeader(code int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.code = code
}
func (r *lockedRecorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.buf.Write(p)
}
func (r *lockedRecorder) Flush() {}
func (r *lockedRecorder) hdr() http.Header {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.h
}
func (r *lockedRecorder) body() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.buf.String()
}

func TestForward_UnreachableCanaryFallsBackToLocalPipeline(t *testing.T) {
	// Grab a dead address.
	dead := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := dead.URL
	dead.Close()

	f := canary.New(config.CanaryConf{Endpoints: []string{url}}, &fakeSet{})
	rec := httptest.NewRecorder()
	body := `{"model":"gpt-x"}`
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	if f.Forward(rec, r) {
		t.Fatal("Forward must return false when the canary is unreachable")
	}
	if rec.Body.Len() != 0 || rec.Code != http.StatusOK && rec.Code != 0 {
		t.Fatalf("w must stay untouched on fallback: code=%d body=%q", rec.Code, rec.Body.String())
	}
	// The body must be restored so the local pipeline can read it again.
	restored, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	if string(restored) != body {
		t.Fatalf("restored body = %q, want %q", restored, body)
	}
}

func TestForward_RoundRobinsEndpoints(t *testing.T) {
	var hits [2]atomic.Int32
	urls := make([]string, 2)
	for i := 0; i < 2; i++ {
		idx := i
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits[idx].Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		defer ts.Close()
		urls[i] = ts.URL
	}
	f := canary.New(config.CanaryConf{Endpoints: urls}, &fakeSet{})
	for i := 0; i < 4; i++ {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{}`))
		if !f.Forward(rec, r) {
			t.Fatalf("Forward #%d returned false", i)
		}
	}
	if hits[0].Load() != 2 || hits[1].Load() != 2 {
		t.Fatalf("hits = %d/%d, want 2/2", hits[0].Load(), hits[1].Load())
	}
}

func TestForward_OversizedBodyNotForwarded(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("oversized body must not reach the canary")
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()
	f := canary.New(config.CanaryConf{Endpoints: []string{ts.URL}}, &fakeSet{})
	big := strings.Repeat("a", (8<<20)+1)
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(big))
	rec := httptest.NewRecorder()
	if f.Forward(rec, r) {
		t.Fatal("oversized body must fall back to the local pipeline (413)")
	}
	restored, _ := io.ReadAll(r.Body)
	if len(restored) != len(big) {
		t.Fatalf("restored body length = %d, want %d", len(restored), len(big))
	}
}
