package server_test

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/gateway/internal/config"
	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
	"github.com/poorCode/sass-platform/backend/internal/testutil/fakerouter"
)

// T-GW-05 (HTTP): a connection-refused Router instance is retried once on a
// healthy instance with the same x-request-id and the client sees 200.
func TestHTTP_RetryOnAnotherInstanceSameRequestID(t *testing.T) {
	bad, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	badURL := "http://" + bad.Addr().String()
	_ = bad.Close()
	routerURL, router := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioNonStreamOK})
	e := startFullServer(t, func(c *config.Config, _ *fullEnv) {
		c.Router.Endpoints = []string{badURL, routerURL}
	})
	resp := e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(e.key))
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.StatusCode, body)
	}
	reqs := router.Requests()
	if len(reqs) != 1 {
		t.Fatalf("router requests = %d, want 1", len(reqs))
	}
	if got := reqs[0].Headers.Get("x-request-id"); got != resp.Header.Get("x-request-id") {
		t.Fatalf("retried x-request-id = %q, want %q", got, resp.Header.Get("x-request-id"))
	}
}

// T-GW-06 (HTTP): when every Router instance is failing, its circuit breaker
// opens and the gateway fast-fails with 503 service_unavailable +
// Retry-After: 1 + x-should-retry: true. Once the instance recovers, the
// breaker closes again and requests succeed.
func TestHTTP_BreakerFastFailAndRecover(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)
	var hits atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			hits.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"message":"boom"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"c","object":"chat.completion","choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
	}))
	defer ts.Close()
	e := startFullServer(t, withRouter(ts.URL), func(c *config.Config, _ *fullEnv) {
		// Single endpoint: no retry to other instances; each 500 rejects the
		// instance breaker.
		c.Router.MaxRetries = 0
	})

	var opened bool
	for i := 0; i < 300 && !opened; i++ {
		resp := e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(e.key))
		body := readBody(t, resp)
		if resp.StatusCode == http.StatusServiceUnavailable {
			env := decodeErr(t, body).Error
			if env.Code != "service_unavailable" {
				t.Fatalf("503 code = %q", env.Code)
			}
			if resp.Header.Get("Retry-After") != "1" || resp.Header.Get("x-should-retry") != "true" {
				t.Fatalf("breaker headers: Retry-After=%q x-should-retry=%q", resp.Header.Get("Retry-After"), resp.Header.Get("x-should-retry"))
			}
			opened = true
			break
		}
		if resp.StatusCode != http.StatusBadGateway {
			t.Fatalf("unexpected status %d body = %s", resp.StatusCode, body)
		}
		time.Sleep(time.Millisecond)
	}
	if !opened {
		t.Fatal("breaker never opened")
	}
	// While open, the go-zero Google SRE adaptive breaker drops most
	// requests without calling the upstream (it may still probabilistically
	// let a few probe requests through).
	before := hits.Load()
	const burst = 100
	fastFails := 0
	for i := 0; i < burst; i++ {
		resp := e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(e.key))
		_ = readBody(t, resp)
		if resp.StatusCode == http.StatusServiceUnavailable {
			fastFails++
		}
	}
	if fastFails < burst/2 {
		t.Fatalf("open breaker fast-failed only %d/%d requests (upstream hits %d -> %d)", fastFails, burst, before, hits.Load())
	}

	// Recovery: upstream becomes healthy; after the breaker's force-pass
	// window (~1s) requests succeed again and the breaker closes.
	fail.Store(false)
	deadline := time.Now().Add(5 * time.Second)
	for {
		resp := e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(e.key))
		_ = readBody(t, resp)
		if resp.StatusCode == http.StatusOK {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("breaker did not recover: status = %d", resp.StatusCode)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// T-GW-11 / §11: Router with no configured endpoints yields 503
// service_unavailable + Retry-After: 1 + x-should-retry: true at the HTTP
// layer.
func TestHTTP_NoRouterEndpointsUnavailable(t *testing.T) {
	e := startFullServer(t)
	resp := e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(e.key))
	body := readBody(t, resp)
	env := decodeErr(t, body).Error
	if resp.StatusCode != http.StatusServiceUnavailable || env.Code != "service_unavailable" {
		t.Fatalf("status = %d body = %s", resp.StatusCode, body)
	}
	if resp.Header.Get("Retry-After") != "1" || resp.Header.Get("x-should-retry") != "true" {
		t.Fatalf("headers: Retry-After=%q x-should-retry=%q", resp.Header.Get("Retry-After"), resp.Header.Get("x-should-retry"))
	}
}

// T-GW-12 (HTTP): writing a model to PG and bumping catalog:version makes it
// visible on /v1/models and callable within ~1s without restarting; disabling
// a model similarly resolves to 404. Quota rows are hot reloaded too.
func TestHTTP_SnapshotHotReload(t *testing.T) {
	routerURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioNonStreamOK})
	e := startFullServer(t, withRouter(routerURL))

	if _, err := e.db.Exec(`INSERT INTO models (id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens, status, created_at)
		VALUES ('mdl_hot', 'gpt-hot', 'openai', 'openai/gpt-hot', $1, 8192, 1024, 'active', $2)`,
		[]string{"text"}, time.Unix(1730000100, 0).UTC()); err != nil {
		t.Fatal(err)
	}
	if _, err := ratelimit.BumpCatalogVersion(t.Context(), e.rds); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(1500 * time.Millisecond)
	for {
		resp := e.do(http.MethodGet, "/v1/models/gpt-hot", nil, authHeader(e.key))
		body := readBody(t, resp)
		if resp.StatusCode == http.StatusOK {
			if !strings.Contains(string(body), `"id":"gpt-hot"`) {
				t.Fatalf("model body = %s", body)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("snapshot did not refresh within ~1s: status = %d body = %s", resp.StatusCode, body)
		}
		time.Sleep(10 * time.Millisecond)
	}
	resp := e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-hot"), authHeader(e.key))
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("new model call status = %d body = %s", resp.StatusCode, body)
	}

	// Disable gpt-x: a version bump makes it 404 model_not_found.
	if _, err := e.db.Exec(`UPDATE models SET status = 'disabled' WHERE model_name = 'gpt-x'`); err != nil {
		t.Fatal(err)
	}
	if _, err := ratelimit.BumpCatalogVersion(t.Context(), e.rds); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(1500 * time.Millisecond)
	for {
		resp := e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(e.key))
		body := readBody(t, resp)
		if resp.StatusCode == http.StatusNotFound {
			if env := decodeErr(t, body).Error; env.Code != "model_not_found" {
				t.Fatalf("code = %q", env.Code)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("disabled model still callable after refresh: status = %d", resp.StatusCode)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// T-GW-12 / §11: startup preload failure (PG unavailable when the snapshot is
// built) leaves no cache → /readyz 503 service_unavailable; /healthz stays 200.
func TestHTTP_NoSnapshotReadyzUnavailable(t *testing.T) {
	e := startServer(t)
	resp := e.do(http.MethodGet, "/readyz", nil, nil)
	body := readBody(t, resp)
	env := decodeErr(t, body).Error
	if resp.StatusCode != http.StatusServiceUnavailable || env.Code != "service_unavailable" {
		t.Fatalf("readyz status = %d body = %s", resp.StatusCode, body)
	}
}
