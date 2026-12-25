package proxy_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/gateway/internal/proxy"
	"github.com/poorCode/sass-platform/backend/internal/testutil/fakerouter"
)

// T-OBS-03 / §3.2: the forwarder reports every upstream attempt with the
// instance endpoint, a result classification and latency.
func TestForward_ObserverReportsInstanceResultAndLatency(t *testing.T) {
	t.Parallel()
	h := fakerouter.New(fakerouter.Options{Scenario: fakerouter.ScenarioNonStreamOK})
	ts := httptest.NewServer(h)
	defer ts.Close()

	f := newForwarder(t, ts.URL, 0)
	type obs struct {
		instance, result string
		latency          int
	}
	var got []obs
	f.SetObserver(func(instance, result string, latencyMs int) {
		got = append(got, obs{instance, result, latencyMs})
	})
	_, appErr := f.Forward(context.Background(), proxy.ForwardInput{
		RequestID: "req_obs", Path: "/v1/chat/completions", Body: chatInput("gpt-x"),
		RouterModelID: "openai/gpt-x", ModelName: "gpt-x", Kind: proxy.KindChat,
	})
	if appErr != nil {
		t.Fatalf("Forward: %v", appErr)
	}
	if len(got) != 1 || got[0].instance != ts.URL || got[0].result != "success" || got[0].latency < 0 {
		t.Fatalf("observer calls = %+v", got)
	}

	// Upstream timeout is reported as upstream_timeout.
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
	}))
	defer slow.Close()
	f2 := newForwarder(t, slow.URL, 50*1000*1000) // 50ms
	f2.SetObserver(func(instance, result string, latencyMs int) {
		got = append(got, obs{instance, result, latencyMs})
	})
	_, appErr = f2.Forward(context.Background(), proxy.ForwardInput{
		RequestID: "req_obs2", Path: "/v1/chat/completions", Body: chatInput("gpt-x"),
		RouterModelID: "openai/gpt-x", ModelName: "gpt-x", Kind: proxy.KindChat,
	})
	if appErr == nil || appErr.Code != "upstream_timeout" {
		t.Fatalf("expected upstream_timeout, got %v", appErr)
	}
	if len(got) != 2 || got[1].result != "upstream_timeout" {
		t.Fatalf("observer calls after timeout = %+v", got)
	}
}
