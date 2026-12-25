package server_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/gateway/internal/config"
	"github.com/poorCode/sass-platform/backend/gateway/internal/server"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/testutil/fakerouter"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// startGateway starts another gateway process sharing the temp PG, Redis and
// fake clock of fe (the stable gateway and the gateway-canary Deployment are
// two processes on the same datastore; deployment.md §6.2).
func startGateway(t *testing.T, fe *fullEnv, routerURL string, canaryCfg config.CanaryConf) *env {
	t.Helper()
	port := freePort(t)
	c := config.Config{
		RestConf:    restConf(port),
		DatabaseURL: dbtest.DatabaseURL(),
		Redis:       redis.RedisConf{Host: dbtest.RedisAddr(), Type: "node"},
		Router: config.RouterConf{
			Endpoints:        []string{routerURL},
			ServiceToken:     "test-service-token",
			TokenHeader:      "X-Platform-Service-Token",
			ConnectTimeout:   5 * time.Second,
			NonStreamTimeout: 5 * time.Second,
		},
		Catalog: config.CatalogConf{
			RefreshInterval:     30 * time.Second,
			VersionPollInterval: 20 * time.Millisecond,
		},
		Canary: canaryCfg,
	}
	srv := server.NewWithClock(c, fe.db, fe.rds, fe.clk)
	e := &env{t: t, cfg: c}
	startAndWait(t, srv, port, e)
	return e
}

func canarySetKey(prefix, projID string) string {
	return "canary:projects:" + prefix + ":" + strings.ToLower(strings.ReplaceAll(projID, "_", ""))
}

func addCanary(t *testing.T, fe *fullEnv, key, projectID string) {
	t.Helper()
	if _, err := fe.rds.SaddCtx(t.Context(), key, projectID); err != nil {
		t.Fatalf("SADD %s: %v", key, err)
	}
	t.Cleanup(func() { _, _ = fe.rds.DelCtx(t.Context(), key) })
}

// deployment.md §6.2: after auth, a project in the canary set is forwarded to
// gateway-canary with X-Canary-Hop: 1; the canary runs the full pipeline and
// returns the response; the stable gateway relays it (headers, body,
// x-request-id) and does not meter the request itself.
func TestCanary_HoppedProjectIsForwardedToCanary(t *testing.T) {
	stableRouterURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioNonStreamOK})
	canaryRouterURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioNonStreamOK})
	fe := startFullServer(t, withRouter(stableRouterURL))
	canary := startGateway(t, fe, canaryRouterURL, config.CanaryConf{Mode: true})
	setKey := canarySetKey("hop", fe.projID)
	addCanary(t, fe, setKey, fe.projID)
	stable := startGateway(t, fe, stableRouterURL, config.CanaryConf{SetKey: setKey, Endpoints: []string{canary.base}})

	resp := stable.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(fe.key))
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.StatusCode, body)
	}
	reqID := resp.Header.Get("x-request-id")
	if !strings.HasPrefix(reqID, "req_") {
		t.Fatalf("x-request-id = %q", reqID)
	}
	if !strings.Contains(string(body), "chat.completion") {
		t.Fatalf("body = %s", body)
	}
	// The canary metered the hopped request under the same request_id.
	ev := waitEvent(t, fe, reqID)
	if ev.CallRecord.ProjectID != fe.projID {
		t.Fatalf("metered project = %q, want %q", ev.CallRecord.ProjectID, fe.projID)
	}
}

// deployment.md §6.2: a project not in the canary set is handled by the
// stable gateway itself.
func TestCanary_UnlistedProjectHandledLocally(t *testing.T) {
	routerURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioNonStreamOK})
	fe := startFullServer(t, withRouter(routerURL))
	setKey := canarySetKey("unlisted", fe.projID)
	stable := startGateway(t, fe, routerURL, config.CanaryConf{SetKey: setKey, Endpoints: []string{"http://127.0.0.1:1"}})

	resp := stable.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(fe.key))
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), "chat.completion") {
		t.Fatalf("body = %s", body)
	}
	_ = waitEvent(t, fe, resp.Header.Get("x-request-id"))
}

// deployment.md §6.2: a request already carrying X-Canary-Hop: 1 is never
// forwarded again, even when the receiving gateway has canary endpoints and
// the project is listed (loop prevention).
func TestCanary_HoppedRequestNotForwardedAgain(t *testing.T) {
	routerURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioNonStreamOK})
	fe := startFullServer(t, withRouter(routerURL))
	setKey := canarySetKey("loop", fe.projID)
	addCanary(t, fe, setKey, fe.projID)
	// Point the gateway at a dead canary endpoint: if the hop header were
	// ignored the request would fail with 503; instead it is handled locally.
	gateway := startGateway(t, fe, routerURL, config.CanaryConf{SetKey: setKey, Endpoints: []string{"http://127.0.0.1:1"}})

	hdrs := authHeader(fe.key)
	hdrs["X-Canary-Hop"] = "1"
	resp := gateway.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), hdrs)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), "chat.completion") {
		t.Fatalf("body = %s", body)
	}
}

// deployment.md §6.2: streaming requests relayed through the canary hop
// arrive intact (SSE frames + [DONE]).
func TestCanary_StreamRelayedThroughHop(t *testing.T) {
	canaryRouterURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioStreamOKWithUsage})
	fe := startFullServer(t, withRouter("http://127.0.0.1:1"))
	canary := startGateway(t, fe, canaryRouterURL, config.CanaryConf{Mode: true})
	setKey := canarySetKey("stream", fe.projID)
	addCanary(t, fe, setKey, fe.projID)
	stable := startGateway(t, fe, "http://127.0.0.1:1", config.CanaryConf{SetKey: setKey, Endpoints: []string{canary.base}})

	resp := stable.do(http.MethodPost, "/v1/chat/completions", streamChatBody("gpt-x", nil), authHeader(fe.key))
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.StatusCode, body)
	}
	frames := parseSSEFrames(t, body)
	if len(frames) < 2 || frames[len(frames)-1] != "[DONE]" {
		t.Fatalf("frames = %v", frames)
	}
}

// deployment.md §6.2: when gateway-canary is unreachable the stable gateway
// falls back to its own pipeline with the request body restored.
func TestCanary_UnreachableCanaryFallsBackLocally(t *testing.T) {
	routerURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioNonStreamOK})
	fe := startFullServer(t, withRouter(routerURL))
	setKey := canarySetKey("fallback", fe.projID)
	addCanary(t, fe, setKey, fe.projID)
	stable := startGateway(t, fe, routerURL, config.CanaryConf{SetKey: setKey, Endpoints: []string{"http://127.0.0.1:1"}})

	resp := stable.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(fe.key))
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), "chat.completion") {
		t.Fatalf("body = %s", body)
	}
}

// deployment.md §6.2: GET /v1/models for a canary-listed project is hopped
// too (the whole /v1 surface follows the project).
func TestCanary_ModelsListHopped(t *testing.T) {
	canaryRouterURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioNonStreamOK})
	fe := startFullServer(t, withRouter("http://127.0.0.1:1"))
	canary := startGateway(t, fe, canaryRouterURL, config.CanaryConf{Mode: true})
	setKey := canarySetKey("models", fe.projID)
	addCanary(t, fe, setKey, fe.projID)
	stable := startGateway(t, fe, "http://127.0.0.1:1", config.CanaryConf{SetKey: setKey, Endpoints: []string{canary.base}})

	resp := stable.do(http.MethodGet, "/v1/models", nil, authHeader(fe.key))
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), `"object":"list"`) {
		t.Fatalf("body = %s", body)
	}
}
