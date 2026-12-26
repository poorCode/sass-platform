package server_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/gateway/internal/config"
	"github.com/poorCode/sass-platform/backend/internal/metering"
	"github.com/zeromicro/go-zero/core/proc"
)

// T-GW-11: /readyz reports 503 service_unavailable when no catalog snapshot
// has been loaded (startup preload failed / PG unavailable).
func TestHTTP_ReadyzNoSnapshot(t *testing.T) {
	e := startServer(t)
	resp := e.do(http.MethodGet, "/readyz", nil, nil)
	body := readBody(t, resp)
	ev := decodeErr(t, body).Error
	if resp.StatusCode != http.StatusServiceUnavailable || ev.Code != "service_unavailable" {
		t.Fatalf("readyz status = %d body = %s, want 503 service_unavailable", resp.StatusCode, body)
	}
	// /healthz stays 200: the process is alive.
	resp = e.do(http.MethodGet, "/healthz", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("healthz status = %d", resp.StatusCode)
	}
	_ = readBody(t, resp)
}

// T-GW-11: graceful shutdown — after the wrap-up (SIGTERM → drain traffic)
// phase, /readyz and new /v1 requests report 503 service_unavailable while an
// in-flight stream keeps running; after the shutdown phase, the stream is
// force-cancelled once DrainTimeout elapses, receives a platform error frame,
// and records an interrupted metering event.
func TestHTTP_GracefulShutdownDrainsAndInterruptsStream(t *testing.T) {
	streamStarted := make(chan struct{}, 1)
	upstreamDone := make(chan struct{})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fl, _ := w.(http.Flusher)
		_, _ = io.WriteString(w, `data: {"id":"c","choices":[{"delta":{"content":"Hello"}}]}`+"\n\n")
		if fl != nil {
			fl.Flush()
		}
		select {
		case streamStarted <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
			close(upstreamDone)
		case <-time.After(5 * time.Second):
		}
	}))
	defer ts.Close()

	e := startFullServer(t, withRouter(ts.URL), func(c *config.Config, _ *fullEnv) {
		c.Graceful.DrainTimeout = 150 * time.Millisecond
		c.Router.StreamIdleTimeout = 5 * time.Second
		c.Router.StreamTotalTimeout = 10 * time.Second
	})

	// Start the stream and read the first frame in the background.
	type streamOutcome struct {
		body []byte
		err  error
	}
	reqIDCh := make(chan string, 1)
	outCh := make(chan streamOutcome, 1)
	go func() {
		req, err := http.NewRequest(http.MethodPost, e.base+"/v1/chat/completions", strings.NewReader(mustJSON(t, streamChatBody("gpt-x", nil))))
		if err != nil {
			outCh <- streamOutcome{err: err}
			return
		}
		req.Header.Set("Authorization", "Bearer "+e.key)
		req.Header.Set("Content-Type", "application/json")
		client := &http.Client{Timeout: 10 * time.Second}
		resp, err := client.Do(req)
		if err != nil {
			outCh <- streamOutcome{err: err}
			return
		}
		reqIDCh <- resp.Header.Get("x-request-id")
		b, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		outCh <- streamOutcome{body: b, err: err}
	}()
	select {
	case <-streamStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("stream did not start")
	}
	reqID := <-reqIDCh

	// Wrap-up phase (SIGTERM → traffic drained): new requests and /readyz are
	// rejected with 503, the in-flight stream is untouched.
	proc.WrapUp()
	time.Sleep(30 * time.Millisecond)
	resp := e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(e.key))
	body := readBody(t, resp)
	env := decodeErr(t, body).Error
	if resp.StatusCode != http.StatusServiceUnavailable || env.Code != "service_unavailable" {
		t.Fatalf("new request during drain: status = %d body = %s", resp.StatusCode, body)
	}
	resp = e.do(http.MethodGet, "/readyz", nil, nil)
	body = readBody(t, resp)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("readyz during drain: status = %d body = %s", resp.StatusCode, body)
	}
	select {
	case out := <-outCh:
		t.Fatalf("stream ended during wrap-up before shutdown: %+v", out)
	case <-time.After(50 * time.Millisecond):
	}

	// Shutdown phase: the stream is force-cancelled after DrainTimeout and
	// receives a platform error frame (no [DONE]).
	go proc.Shutdown()
	var out streamOutcome
	select {
	case out = <-outCh:
	case <-time.After(3 * time.Second):
		t.Fatal("stream was not force-cancelled after drain timeout")
	}
	if out.err != nil {
		t.Fatalf("stream read error: %v", out.err)
	}
	frames := parseSSEFrames(t, out.body)
	last := frames[len(frames)-1]
	if last == "[DONE]" {
		t.Fatalf("interrupted shutdown stream ended with [DONE]: %s", out.body)
	}
	env = decodeErr(t, []byte(last)).Error
	if env.RequestID == nil || *env.RequestID != reqID {
		t.Fatalf("error frame = %s", last)
	}
	// Upstream request was cancelled.
	select {
	case <-upstreamDone:
	case <-time.After(3 * time.Second):
		t.Fatal("upstream request was not cancelled on force-cancel")
	}
	ev := waitEvent(t, e, reqID)
	if !ev.CallRecord.Stream || !ev.CallRecord.Metered {
		t.Fatalf("call record = %+v", ev.CallRecord)
	}
	if ev.UsageEvent == nil || ev.UsageEvent.Status != metering.StatusInterrupted {
		t.Fatalf("usage event = %+v", ev.UsageEvent)
	}
}
