package server_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/gateway/internal/config"
	"github.com/poorCode/sass-platform/backend/internal/metering"
	"github.com/poorCode/sass-platform/backend/internal/metrics"
	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
	"github.com/poorCode/sass-platform/backend/internal/testutil/fakerouter"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// startFakeRouter starts an in-process fake Router and returns its URL and
// handler.
func startFakeRouter(t *testing.T, opts fakerouter.Options) (string, *fakerouter.Handler) {
	t.Helper()
	h := fakerouter.New(opts)
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts.URL, h
}

func chatBody(model string) map[string]any {
	return map[string]any{
		"model": model,
		"messages": []map[string]any{
			{"role": "user", "content": "Hello there"},
		},
		"temperature":           0.2,
		"max_completion_tokens": 64,
		"tools":                 []map[string]any{{"type": "function", "function": map[string]any{"name": "calc"}}},
	}
}

// streamEvents returns the metering events with request_id.
func streamEvents(t *testing.T, e *fullEnv, requestID string) []metering.Event {
	t.Helper()
	v, err := e.rds.DoCtx(t.Context(), "XRANGE", metering.StreamName, "-", "+")
	if err != nil {
		t.Fatalf("XRANGE: %v", err)
	}
	entries, _ := v.([]any)
	var out []metering.Event
	for _, entry := range entries {
		fields, ok := entry.([]any)
		if !ok || len(fields) != 2 {
			continue
		}
		kv, ok := fields[1].([]any)
		if !ok {
			continue
		}
		m := map[string]string{}
		for i := 0; i+1 < len(kv); i += 2 {
			k, _ := kv[i].(string)
			val, _ := kv[i+1].(string)
			m[k] = val
		}
		var cr metering.CallRecord
		if err := json.Unmarshal([]byte(m["call_record"]), &cr); err != nil || cr.RequestID != requestID {
			continue
		}
		ev := metering.Event{CallRecord: cr}
		if raw, ok := m["usage_event"]; ok && raw != "" {
			var ue metering.UsageEvent
			if err := json.Unmarshal([]byte(raw), &ue); err == nil {
				ev.UsageEvent = &ue
			}
		}
		out = append(out, ev)
	}
	return out
}

// waitEvent polls the metering stream briefly (enqueue happens in a defer
// before the handler returns, so normally it is already present).
func waitEvent(t *testing.T, e *fullEnv, requestID string) metering.Event {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if evs := streamEvents(t, e, requestID); len(evs) > 0 {
			return evs[0]
		}
		if time.Now().After(deadline) {
			t.Fatalf("no metering event for request %s", requestID)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func withRouter(url string) func(*config.Config, *fullEnv) {
	return func(c *config.Config, _ *fullEnv) {
		c.Router.Endpoints = []string{url}
	}
}

// T-GW-01 + T-GW-09: happy path non-stream chat completion. The pipeline
// authenticates, resolves the model, applies rate-limit headers, forwards
// with model replaced by router_model_id + internal token + traceparent +
// x-request-id, passes other fields verbatim, and emits a metered event.
func TestHTTP_ChatCompletionsHappyPathAndForwarding(t *testing.T) {
	routerURL, router := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioNonStreamOK})
	e := startFullServer(t, withRouter(routerURL))

	resp := e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(e.key))
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.StatusCode, body)
	}
	reqID := resp.Header.Get("x-request-id")
	if !strings.HasPrefix(reqID, "req_") {
		t.Fatalf("x-request-id = %q", reqID)
	}
	// Rate-limit headers are attached on success.
	for _, h := range []string{
		"x-ratelimit-limit-requests", "x-ratelimit-remaining-requests", "x-ratelimit-reset-requests",
		"x-ratelimit-limit-tokens", "x-ratelimit-remaining-tokens", "x-ratelimit-reset-tokens",
	} {
		if resp.Header.Get(h) == "" {
			t.Errorf("missing success header %s", h)
		}
	}
	var cc map[string]any
	decodeJSON(t, body, &cc)
	if cc["object"] != "chat.completion" {
		t.Fatalf("response = %s", body)
	}
	// The fake Router echoes the model it received (router_model_id).
	if cc["model"] != "openai/gpt-x" {
		t.Fatalf("response model = %v, want openai/gpt-x (router model id)", cc["model"])
	}

	// Forwarding assertions (T-GW-09).
	reqs := router.Requests()
	if len(reqs) != 1 {
		t.Fatalf("router received %d requests, want 1", len(reqs))
	}
	rq := reqs[0]
	if rq.Path != "/v1/chat/completions" || rq.Method != http.MethodPost {
		t.Fatalf("router saw %s %s", rq.Method, rq.Path)
	}
	if got := rq.Headers.Get("Authorization"); got != "" {
		t.Fatalf("client Authorization leaked to Router: %q", got)
	}
	if got := rq.Headers.Get("X-Platform-Service-Token"); got != "test-service-token" {
		t.Fatalf("service token header = %q", got)
	}
	if got := rq.Headers.Get("x-request-id"); got != reqID {
		t.Fatalf("router x-request-id = %q, want %q", got, reqID)
	}
	tp := rq.Headers.Get("traceparent")
	if !strings.HasPrefix(tp, "00-") || len(tp) != 55 {
		t.Fatalf("traceparent = %q", tp)
	}
	var fwd map[string]any
	decodeJSON(t, rq.Body, &fwd)
	if fwd["model"] != "openai/gpt-x" {
		t.Fatalf("forwarded model = %v", fwd["model"])
	}
	// Other fields pass through verbatim (minimal parse only).
	if fwd["temperature"] != 0.2 {
		t.Fatalf("temperature = %v", fwd["temperature"])
	}
	if fwd["max_completion_tokens"] != float64(64) {
		t.Fatalf("max_completion_tokens = %v", fwd["max_completion_tokens"])
	}
	if tools, ok := fwd["tools"].([]any); !ok || len(tools) != 1 {
		t.Fatalf("tools = %v", fwd["tools"])
	}
	if msgs, ok := fwd["messages"].([]any); !ok || len(msgs) != 1 {
		t.Fatalf("messages = %v", fwd["messages"])
	}

	// Metering event: metered, usage from upstream, correct identifiers.
	ev := waitEvent(t, e, reqID)
	cr := ev.CallRecord
	if cr.OrgID != e.orgID || cr.ProjectID != e.projID || cr.APIKeyID != e.keyID {
		t.Fatalf("call record ids = %+v", cr)
	}
	if cr.Endpoint != "/v1/chat/completions" || cr.Model == nil || *cr.Model != "gpt-x" || cr.HTTPStatus != 200 || !cr.Metered || cr.Stream {
		t.Fatalf("call record = %+v", cr)
	}
	if ev.UsageEvent == nil {
		t.Fatal("usage event missing")
	}
	ue := ev.UsageEvent
	if ue.ModelID != "mdl_active" || ue.ModelName != "gpt-x" || ue.InputTokens != 10 || ue.OutputTokens != 5 || ue.TotalTokens != 15 || ue.Estimated || ue.Status != "success" {
		t.Fatalf("usage event = %+v", ue)
	}
	if cr.TokenSnapshot == nil || cr.TokenSnapshot.TotalTokens != 15 {
		t.Fatalf("token snapshot = %+v", cr.TokenSnapshot)
	}
}

// T-GW-01: pipeline ordering —
// invalid X-Client-Request-Id checked before auth (400 not 401);
// missing API key → 401 missing_api_key with x-request-id;
// catalog check before rate limit (unknown model → 404 even when the
// project's RPM window is exhausted);
// rate limit → 429 with retry headers;
// valid X-Client-Request-Id echoed and recorded.
func TestHTTP_PipelineOrder(t *testing.T) {
	routerURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioNonStreamOK})
	e := startFullServer(t, withRouter(routerURL))

	// 1. X-Client-Request-Id before auth.
	resp := e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), map[string]string{
		"X-Client-Request-Id": "cl\u00e9-request",
	})
	body := readBody(t, resp)
	ev := decodeErr(t, body).Error
	if resp.StatusCode != http.StatusBadRequest || ev.Code != "invalid_request" || ev.Param == nil || *ev.Param != "X-Client-Request-Id" {
		t.Fatalf("bad client request id: status = %d body = %s", resp.StatusCode, body)
	}
	if resp.Header.Get("x-request-id") == "" || ev.RequestID == nil || *ev.RequestID != resp.Header.Get("x-request-id") {
		t.Fatalf("x-request-id mismatch: header %q body %s", resp.Header.Get("x-request-id"), body)
	}

	// 2. Missing API key after valid client id.
	resp = e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), map[string]string{"X-Client-Request-Id": "cli-1"})
	body = readBody(t, resp)
	ev = decodeErr(t, body).Error
	if resp.StatusCode != http.StatusUnauthorized || ev.Code != "missing_api_key" {
		t.Fatalf("missing key: status = %d body = %s", resp.StatusCode, body)
	}
	if resp.Header.Get("x-request-id") == "" {
		t.Fatal("x-request-id missing on 401")
	}
	// The validated client request id is echoed as soon as it passes the
	// validation step (before auth runs).
	if resp.Header.Get("X-Client-Request-Id") != "cli-1" {
		t.Fatalf("valid client request id not echoed: %q", resp.Header.Get("X-Client-Request-Id"))
	}

	// 3. Unknown model → 404 model_not_found (authenticated).
	resp = e.do(http.MethodPost, "/v1/chat/completions", chatBody("nope"), authHeader(e.key))
	body = readBody(t, resp)
	ev = decodeErr(t, body).Error
	if resp.StatusCode != http.StatusNotFound || ev.Code != "model_not_found" {
		t.Fatalf("unknown model: status = %d body = %s", resp.StatusCode, body)
	}

	// 4. Rate limit before forward: set RPM=1 for this project; the first
	// call succeeds, the second is 429 rate_limit_exceeded with headers.
	if _, err := e.db.Exec(`INSERT INTO quotas (org_id, project_id, rpm, tpm, concurrency, monthly_token_quota)
		VALUES ($1, $2, 1, 1000000, 10, 100000000)`, e.orgID, e.projID); err != nil {
		t.Fatal(err)
	}
	// Quota changes are picked up via the snapshot hot reload: bump
	// catalog:version and wait for the gateway to refresh (ADR-0012).
	if _, err := ratelimit.BumpCatalogVersion(t.Context(), e.rds); err != nil {
		t.Fatal(err)
	}
	// A 200 alone does not prove the refreshed quota is live: before the
	// snapshot swap the default RPM (600) allows the call too. Wait until the
	// response advertises the new limit (RPM=1) so the next call hits 429.
	// Each probe clears the RPM window first so probes issued before the
	// refresh cannot consume the single slot once the new quota goes live.
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, err := e.rds.DelCtx(t.Context(), ratelimit.RPMKey(e.projID)); err != nil {
			t.Fatal(err)
		}
		resp = e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), map[string]string{
			"Authorization":       "Bearer " + e.key,
			"X-Client-Request-Id": "cli-2",
		})
		_ = readBody(t, resp)
		if resp.StatusCode == http.StatusOK && resp.Header.Get("x-ratelimit-limit-requests") == "1" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("quota change never became effective: status = %d limit = %q",
				resp.StatusCode, resp.Header.Get("x-ratelimit-limit-requests"))
		}
		time.Sleep(10 * time.Millisecond)
	}
	if resp.Header.Get("X-Client-Request-Id") != "cli-2" {
		t.Fatalf("valid client request id not echoed: %q", resp.Header.Get("X-Client-Request-Id"))
	}
	evs := streamEvents(t, e, resp.Header.Get("x-request-id"))
	if len(evs) == 0 || evs[0].CallRecord.ClientRequestID == nil || *evs[0].CallRecord.ClientRequestID != "cli-2" {
		t.Fatalf("client_request_id not recorded: %+v", evs)
	}

	resp = e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(e.key))
	body = readBody(t, resp)
	ev = decodeErr(t, body).Error
	if resp.StatusCode != http.StatusTooManyRequests || ev.Code != "rate_limit_exceeded" {
		t.Fatalf("rate limited: status = %d body = %s", resp.StatusCode, body)
	}
	for _, h := range []string{"Retry-After", "retry-after-ms", "x-should-retry", "x-ratelimit-limit-requests", "x-ratelimit-remaining-requests"} {
		if resp.Header.Get(h) == "" {
			t.Errorf("429 missing header %s", h)
		}
	}
	if resp.Header.Get("x-should-retry") != "true" {
		t.Errorf("x-should-retry = %q", resp.Header.Get("x-should-retry"))
	}
	if resp.Header.Get("x-request-id") == "" {
		t.Error("429 missing x-request-id")
	}
	// The rejected call produced a CallRecord (metered=false, preflight_rejected).
	rejected := waitEvent(t, e, resp.Header.Get("x-request-id"))
	if rejected.CallRecord.Metered || rejected.UsageEvent != nil || rejected.CallRecord.HTTPStatus != 429 ||
		rejected.CallRecord.UsageNote == nil || *rejected.CallRecord.UsageNote != metering.NotePreflightRejected {
		t.Fatalf("rejected call record = %+v", rejected.CallRecord)
	}

	// 5. Catalog check precedes rate limit: with RPM exhausted, an unknown
	// model is still 404 model_not_found, not 429.
	resp = e.do(http.MethodPost, "/v1/chat/completions", chatBody("nope"), authHeader(e.key))
	body = readBody(t, resp)
	ev = decodeErr(t, body).Error
	if resp.StatusCode != http.StatusNotFound || ev.Code != "model_not_found" {
		t.Fatalf("unknown model while rate-limited: status = %d body = %s", resp.StatusCode, body)
	}
}

// T-GW-08: request bodies over 8MB (regular and chunked) return 413
// request_too_large.
func TestHTTP_RequestBodyTooLarge(t *testing.T) {
	routerURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioNonStreamOK})
	e := startFullServer(t, withRouter(routerURL))

	big := bytes.Repeat([]byte("a"), 8<<20+1024)
	// Regular body with Content-Length.
	resp := e.do(http.MethodPost, "/v1/embeddings", big, map[string]string{"Authorization": "Bearer " + e.key, "Content-Type": "application/json"})
	body := readBody(t, resp)
	ev := decodeErr(t, body).Error
	if resp.StatusCode != http.StatusRequestEntityTooLarge || ev.Code != "request_too_large" {
		t.Fatalf("oversize body: status = %d body = %.200s", resp.StatusCode, body)
	}

	// Chunked body without Content-Length.
	pr, pw := io.Pipe()
	go func() {
		_, _ = pw.Write(big)
		_ = pw.Close()
	}()
	req, err := http.NewRequest(http.MethodPost, e.base+"/v1/embeddings", pr)
	if err != nil {
		t.Fatal(err)
	}
	req.ContentLength = -1
	req.Header.Set("Authorization", "Bearer "+e.key)
	req.Header.Set("Content-Type", "application/json")
	resp, err = e.client.Do(req)
	if err != nil {
		t.Fatalf("chunked request: %v", err)
	}
	body = readBody(t, resp)
	ev = decodeErr(t, body).Error
	if resp.StatusCode != http.StatusRequestEntityTooLarge || ev.Code != "request_too_large" {
		t.Fatalf("oversize chunked body: status = %d body = %.200s", resp.StatusCode, body)
	}
}

// T-GW-10: when the upstream non-stream response lacks usage, the gateway
// estimates it with the local estimator, backfills the response usage, and
// marks the metering event estimated=true with usage_note.
func TestHTTP_NonStreamUsageBackfill(t *testing.T) {
	var gotBody []byte
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-no-usage","object":"chat.completion","created":1730000000,"model":"openai/gpt-x","choices":[{"index":0,"message":{"role":"assistant","content":"Hello from the router"},"finish_reason":"stop"}]}`))
	}))
	defer ts.Close()
	e := startFullServer(t, withRouter(ts.URL))
	_ = gotBody

	resp := e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(e.key))
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.StatusCode, body)
	}
	var cc struct {
		Usage *struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
			TotalTokens      int `json:"total_tokens"`
		} `json:"usage"`
	}
	decodeJSON(t, body, &cc)
	if cc.Usage == nil || cc.Usage.TotalTokens <= 0 || cc.Usage.CompletionTokens <= 0 || cc.Usage.PromptTokens <= 0 {
		t.Fatalf("usage not backfilled: %s", body)
	}
	if cc.Usage.TotalTokens != cc.Usage.PromptTokens+cc.Usage.CompletionTokens {
		t.Fatalf("usage total mismatch: %+v", cc.Usage)
	}
	ev := waitEvent(t, e, resp.Header.Get("x-request-id"))
	if ev.UsageEvent == nil || !ev.UsageEvent.Estimated {
		t.Fatalf("usage event = %+v, want estimated=true", ev.UsageEvent)
	}
	if ev.CallRecord.UsageNote == nil || *ev.CallRecord.UsageNote != metering.NoteUsageMissingInterrupted {
		t.Fatalf("usage_note = %v", ev.CallRecord.UsageNote)
	}
	if ev.UsageEvent.TotalTokens != int64(cc.Usage.TotalTokens) {
		t.Fatalf("event total = %d, response total = %d", ev.UsageEvent.TotalTokens, cc.Usage.TotalTokens)
	}
}

// T-GW-08 + T-GW-09: POST /v1/embeddings forwards non-stream, replaces model
// with router_model_id, and passes usage through when the upstream supplies it.
func TestHTTP_Embeddings(t *testing.T) {
	var seenPath string
	var seenBody []byte
	var seenHeaders http.Header
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPath = r.URL.Path
		seenHeaders = r.Header.Clone()
		seenBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[{"object":"embedding","index":0,"embedding":[0.1,0.2]}],"model":"internal/embed-x","usage":{"prompt_tokens":4,"total_tokens":4}}`))
	}))
	defer ts.Close()
	e := startFullServer(t, withRouter(ts.URL))

	resp := e.do(http.MethodPost, "/v1/embeddings", map[string]any{"model": "embed-x", "input": "hello world", "encoding_format": "float"}, authHeader(e.key))
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.StatusCode, body)
	}
	if seenPath != "/v1/embeddings" {
		t.Fatalf("router path = %q", seenPath)
	}
	if seenHeaders.Get("X-Platform-Service-Token") != "test-service-token" || seenHeaders.Get("Authorization") != "" {
		t.Fatalf("headers = %v", seenHeaders)
	}
	var fwd map[string]any
	decodeJSON(t, seenBody, &fwd)
	if fwd["model"] != "internal/embed-x" || fwd["input"] != "hello world" || fwd["encoding_format"] != "float" {
		t.Fatalf("forwarded body = %s", seenBody)
	}
	var out map[string]any
	decodeJSON(t, body, &out)
	if out["object"] != "list" || out["usage"] == nil {
		t.Fatalf("response = %s", body)
	}
	ev := waitEvent(t, e, resp.Header.Get("x-request-id"))
	if ev.UsageEvent == nil || ev.UsageEvent.Estimated || ev.UsageEvent.InputTokens != 4 || ev.UsageEvent.TotalTokens != 4 {
		t.Fatalf("embeddings usage event = %+v", ev.UsageEvent)
	}
}

// T-GW-07 (non-stream subset) / T-GW-08: upstream errors are mapped into the
// platform envelope with x-request-id; no metered usage event.
func TestHTTP_UpstreamErrorMapping(t *testing.T) {
	cases := []struct {
		scenario   fakerouter.Scenario
		wantStatus int
		wantCode   string
	}{
		{fakerouter.ScenarioBadRequestKnownCode, 400, "context_length_exceeded"},
		{fakerouter.ScenarioBadRequestUnknownCode, 400, "invalid_request"},
		{fakerouter.ScenarioUnauthorized, 502, "upstream_error"},
		{fakerouter.ScenarioForbidden, 502, "upstream_error"},
		{fakerouter.ScenarioNotFound, 502, "upstream_error"},
		{fakerouter.ScenarioRateLimited, 503, "service_unavailable"},
		{fakerouter.ScenarioInternalServerError, 502, "upstream_error"},
		{fakerouter.ScenarioBadGateway, 502, "upstream_error"},
		{fakerouter.ScenarioServiceUnavailable, 503, "service_unavailable"},
		{fakerouter.ScenarioGatewayTimeout, 504, "upstream_timeout"},
	}
	for _, tc := range cases {
		t.Run(string(tc.scenario), func(t *testing.T) {
			routerURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: tc.scenario})
			e := startFullServer(t, withRouter(routerURL))
			resp := e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(e.key))
			body := readBody(t, resp)
			ev := decodeErr(t, body).Error
			if resp.StatusCode != tc.wantStatus || ev.Code != tc.wantCode {
				t.Fatalf("status = %d code = %q body = %s, want %d %s", resp.StatusCode, ev.Code, body, tc.wantStatus, tc.wantCode)
			}
			if resp.Header.Get("x-request-id") == "" || ev.RequestID == nil {
				t.Fatalf("missing request_id: header %q body %s", resp.Header.Get("x-request-id"), body)
			}
			cr := waitEvent(t, e, resp.Header.Get("x-request-id")).CallRecord
			if cr.Metered || cr.HTTPStatus != tc.wantStatus || cr.ErrorCode == nil || *cr.ErrorCode != tc.wantCode {
				t.Fatalf("call record = %+v", cr)
			}
			if tc.scenario == fakerouter.ScenarioRateLimited && resp.Header.Get("Retry-After") != "2" {
				t.Errorf("Retry-After = %q, want 2", resp.Header.Get("Retry-After"))
			}
			// v1-contract §6: mapped 400s carry x-should-retry: false.
			if tc.wantStatus == http.StatusBadRequest {
				if got := resp.Header.Get("x-should-retry"); got != "false" {
					t.Errorf("400 x-should-retry = %q, want false", got)
				}
			}
		})
	}
}

// T-GW-01: body validation — invalid JSON and missing model produce 400
// invalid_request with request_id.
func TestHTTP_BodyValidation(t *testing.T) {
	routerURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioNonStreamOK})
	e := startFullServer(t, withRouter(routerURL))
	cases := []struct {
		name      string
		body      string
		wantParam string
	}{
		{"malformed json", `{"model":`, ""},
		{"missing model", `{"messages":[]}`, "model"},
		{"empty model", `{"model":""}`, "model"},
		{"model not string", `{"model":123}`, "model"},
		{"stream not bool", `{"model":"gpt-x","stream":"yes"}`, "stream"},
	}
	for _, tc := range cases {
		resp := e.do(http.MethodPost, "/v1/chat/completions", tc.body, authHeader(e.key))
		body := readBody(t, resp)
		ev := decodeErr(t, body).Error
		if resp.StatusCode != http.StatusBadRequest || ev.Code != "invalid_request" {
			t.Fatalf("%s: status = %d body = %s", tc.name, resp.StatusCode, body)
		}
		if tc.wantParam != "" && (ev.Param == nil || *ev.Param != tc.wantParam) {
			t.Fatalf("%s: param = %v, want %q", tc.name, ev.Param, tc.wantParam)
		}
		// v1-contract §6: gateway 400s carry x-should-retry: false.
		if got := resp.Header.Get("x-should-retry"); got != "false" {
			t.Fatalf("%s: x-should-retry = %q, want false", tc.name, got)
		}
	}
}

// T-GW-11 (partial): /readyz is 200 when PG + Redis are reachable and the
// catalog snapshot is loaded.
func TestHTTP_Readyz(t *testing.T) {
	routerURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioNonStreamOK})
	e := startFullServer(t, withRouter(routerURL))
	resp := e.do(http.MethodGet, "/readyz", nil, nil)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("readyz status = %d body = %s", resp.StatusCode, body)
	}
}

// T-MT-04: XADD fails (Redis unreachable) → gateway writes directly to PG;
// the request still succeeds and the call record + usage event land in PG
// exactly once. The auth path falls back to PG, and the limiter fails open.
func TestHTTP_MeteringFallbackDirectPGWhenXAddFails(t *testing.T) {
	routerURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioNonStreamOK})
	down := closedRedisAddr(t)
	spool := t.TempDir()
	e := startFullServer(t, withRouter(routerURL), func(c *config.Config, fe *fullEnv) {
		// Align the fake clock with the migrations' monthly partitions.
		fe.clk.Set(time.Now().UTC())
		c.Redis = redis.RedisConf{Host: down, Type: "node", NonBlock: true, PingTimeout: 100 * time.Millisecond}
		c.Metering.SpoolDir = spool
		c.Metering.PGRetries = 2
	})
	resp := e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(e.key))
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body = %s (metering failure must not fail the request)", resp.StatusCode, body)
	}
	reqID := resp.Header.Get("x-request-id")
	// Enqueue runs in the handler's defer after the response is written and
	// the go-zero Redis client retries the refused dial for ~1.7s before
	// returning, so poll for the direct PG write.
	var n int
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		if err := e.db.QueryRow(`SELECT count(*) FROM usage_events WHERE request_id = $1`, reqID).Scan(&n); err == nil && n == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if n != 1 {
		t.Fatalf("usage_events rows for %s = %d, want 1 (direct PG fallback)", reqID, n)
	}
	if err := e.db.QueryRow(`SELECT count(*) FROM call_records WHERE request_id = $1 AND metered = true`, reqID).Scan(&n); err != nil {
		t.Fatalf("query call_records: %v", err)
	}
	if n != 1 {
		t.Fatalf("call_records rows for %s = %d, want 1", reqID, n)
	}
	entries, _ := os.ReadDir(spool)
	if len(entries) != 0 {
		t.Fatalf("spool should be empty when direct PG succeeded: %v", entries)
	}
}

// T-MT-04: when both XADD and the direct PG write fail (here: the current
// month's usage_events partition is missing) the gateway spools the event to
// local disk and the request still succeeds; the gateway's spool replay task
// then writes it to PG once the partition exists, leaving exactly one row.
func TestHTTP_MeteringFallbackSpoolThenReplayTask(t *testing.T) {
	routerURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioNonStreamOK})
	down := closedRedisAddr(t)
	spool := t.TempDir()
	e := startFullServer(t, withRouter(routerURL), func(c *config.Config, fe *fullEnv) {
		fe.clk.Set(time.Now().UTC())
		c.Redis = redis.RedisConf{Host: down, Type: "node", NonBlock: true, PingTimeout: 100 * time.Millisecond}
		c.Metering.SpoolDir = spool
		c.Metering.PGRetries = 1
		c.Metering.ReplayInterval = 50 * time.Millisecond
	})
	// Drop the current-month partition so the direct PG write fails loudly.
	now := time.Now().UTC()
	part := fmt.Sprintf("usage_events_%04d_%02d", now.Year(), now.Month())
	if _, err := e.db.Exec(`DROP TABLE IF EXISTS ` + part); err != nil {
		t.Fatalf("drop partition: %v", err)
	}
	resp := e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(e.key))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d (metering failure must not fail the request)", resp.StatusCode)
	}
	reqID := resp.Header.Get("x-request-id")
	var entries []os.DirEntry
	var err error
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		entries, err = os.ReadDir(spool)
		if err == nil && len(entries) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil || len(entries) == 0 {
		t.Fatalf("expected a spooled file, got %v (%v)", entries, err)
	}
	// Review A5: the metering_spool_files gauge reflects the spooled file.
	deadline = time.Now().Add(2 * time.Second)
	for {
		if testutil.ToFloat64(metrics.Default().MeteringSpoolFiles) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("metering_spool_files gauge = %v after spooling, want > 0", testutil.ToFloat64(metrics.Default().MeteringSpoolFiles))
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Restore the partition; the replay task picks the file up and removes it.
	if _, err := e.db.Exec(fmt.Sprintf(`CREATE TABLE %s PARTITION OF usage_events FOR VALUES FROM ('%s') TO ('%s')`,
		part, time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).Format("2006-01-02"),
		time.Date(now.Year(), now.Month()+1, 1, 0, 0, 0, 0, time.UTC).Format("2006-01-02"))); err != nil {
		t.Fatalf("recreate partition: %v", err)
	}
	deadline = time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		var n int
		if err := e.db.QueryRow(`SELECT count(*) FROM usage_events WHERE request_id = $1`, reqID).Scan(&n); err == nil && n == 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	var n int
	if err := e.db.QueryRow(`SELECT count(*) FROM usage_events WHERE request_id = $1`, reqID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("usage_events after replay = %d (err %v), want 1", n, err)
	}
	if err := e.db.QueryRow(`SELECT count(*) FROM call_records WHERE request_id = $1`, reqID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("call_records after replay = %d (err %v), want 1", n, err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if entries, _ := os.ReadDir(spool); len(entries) == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if entries, _ := os.ReadDir(spool); len(entries) != 0 {
		t.Fatalf("spool not drained after replay: %v", entries)
	}
	// Review A5: after the replay pass drains the spool the gauge returns to 0.
	deadline = time.Now().Add(2 * time.Second)
	for testutil.ToFloat64(metrics.Default().MeteringSpoolFiles) != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("metering_spool_files gauge = %v after replay, want 0", testutil.ToFloat64(metrics.Default().MeteringSpoolFiles))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// T-AUD-10: upstream_error on a call record carries whitelisted keys only,
// scrubbed of secrets, bounded to 1KB; error_message is platform text.
func TestHTTP_UpstreamErrorWhitelistedAndScrubbed(t *testing.T) {
	routerURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioUnauthorized})
	e := startFullServer(t, withRouter(routerURL))
	resp := e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(e.key))
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	reqID := resp.Header.Get("x-request-id")
	cr := waitEvent(t, e, reqID).CallRecord
	if len(cr.UpstreamError) == 0 {
		t.Fatal("upstream_error not recorded")
	}
	if len(cr.UpstreamError) > 1024 {
		t.Fatalf("upstream_error len = %d > 1024", len(cr.UpstreamError))
	}
	var m map[string]any
	if err := json.Unmarshal(cr.UpstreamError, &m); err != nil {
		t.Fatalf("upstream_error invalid JSON: %v", err)
	}
	for k := range m {
		if k != "type" && k != "code" && k != "message" {
			t.Fatalf("non-whitelisted key %q", k)
		}
	}
	if m["type"] != "authentication_error" || m["code"] != "invalid_api_key" {
		t.Fatalf("upstream_error = %v", m)
	}
	// error_message is the platform's own text, never the upstream message.
	if cr.ErrorMessage == nil || *cr.ErrorMessage == "invalid credentials" {
		t.Fatalf("error_message = %v", cr.ErrorMessage)
	}
}

func closedRedisAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	return addr
}

// Review A3: a project whose quotas row has monthly_token_quota = 0 (valid per
// CHECK >= 0) must be rejected with 429 quota_exceeded rather than having the
// zero replaced by the platform default.
func TestHTTP_ZeroMonthlyQuotaRejectsWithQuotaExceeded(t *testing.T) {
	routerURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioNonStreamOK})
	e := startFullServer(t, withRouter(routerURL))

	if _, err := e.db.Exec(`INSERT INTO quotas (org_id, project_id, rpm, tpm, concurrency, monthly_token_quota)
		VALUES ($1, $2, 100, 1000000, 10, 0)`, e.orgID, e.projID); err != nil {
		t.Fatal(err)
	}
	if _, err := ratelimit.BumpCatalogVersion(t.Context(), e.rds); err != nil {
		t.Fatal(err)
	}
	var resp *http.Response
	deadline := time.Now().Add(2 * time.Second)
	for {
		resp = e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(e.key))
		body := readBody(t, resp)
		if resp.StatusCode == http.StatusTooManyRequests {
			ev := decodeErr(t, body).Error
			if ev.Code != "quota_exceeded" {
				t.Fatalf("429 code = %q, want quota_exceeded (body %s)", ev.Code, body)
			}
			if got := resp.Header.Get("x-should-retry"); got != "false" {
				t.Errorf("x-should-retry = %q, want false", got)
			}
			if got := resp.Header.Get("Retry-After"); got != "" {
				t.Errorf("quota_exceeded must not carry Retry-After, got %q", got)
			}
			if ev.Message == "" || !strings.Contains(ev.Message, "monthly token quota limit is 0") {
				t.Errorf("message = %q, want it to name the zero monthly quota", ev.Message)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("quota change never became effective: status = %d body = %s", resp.StatusCode, body)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Review A15: limiter Redis failure fails open (request allowed) and counts
// gateway_ratelimit_fail_open_total for the alert (ADR-0007, observability §3.1/§4).
func TestHTTP_RateLimitFailOpenIncrementsMetric(t *testing.T) {
	routerURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioNonStreamOK})
	down := closedRedisAddr(t)
	e := startFullServer(t, withRouter(routerURL), func(c *config.Config, fe *fullEnv) {
		c.Redis = redis.RedisConf{Host: down, Type: "node", NonBlock: true, PingTimeout: 100 * time.Millisecond}
	})
	before := testutil.ToFloat64(metrics.Default().GatewayRateLimitFailOpen)
	resp := e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(e.key))
	_ = readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 (fail-open must allow the request)", resp.StatusCode)
	}
	after := testutil.ToFloat64(metrics.Default().GatewayRateLimitFailOpen)
	if after != before+1 {
		t.Fatalf("gateway_ratelimit_fail_open_total = %v, want %v (incremented once)", after, before+1)
	}
}
