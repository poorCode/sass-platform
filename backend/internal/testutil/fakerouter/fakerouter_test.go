package fakerouter_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/testutil/fakerouter"
)

func start(t *testing.T, opts fakerouter.Options) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(fakerouter.New(opts))
	t.Cleanup(srv.Close)
	return srv
}

func post(t *testing.T, srv *httptest.Server, body string) *http.Response {
	t.Helper()
	resp, err := srv.Client().Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func readBody(t *testing.T, resp *http.Response) string {
	t.Helper()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return string(b)
}

func decode(t *testing.T, body string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("decode json %q: %v", body, err)
	}
	return out
}

func TestCatalogueCoversEveryRequiredScenario(t *testing.T) {
	required := []fakerouter.Scenario{
		fakerouter.ScenarioNonStreamOK,
		fakerouter.ScenarioStreamOKWithUsage,
		fakerouter.ScenarioStreamOKNoUsage,
		fakerouter.ScenarioStreamMidErrorFrame,
		fakerouter.ScenarioStreamAbruptClose,
		fakerouter.ScenarioSlowFirstByte,
		fakerouter.ScenarioIdleBetweenChunks,
		fakerouter.ScenarioBadRequestKnownCode,
		fakerouter.ScenarioBadRequestUnknownCode,
		fakerouter.ScenarioUnauthorized,
		fakerouter.ScenarioForbidden,
		fakerouter.ScenarioNotFound,
		fakerouter.ScenarioRateLimited,
		fakerouter.ScenarioInternalServerError,
		fakerouter.ScenarioBadGateway,
		fakerouter.ScenarioServiceUnavailable,
		fakerouter.ScenarioGatewayTimeout,
		fakerouter.ScenarioConnectionRefused,
		fakerouter.ScenarioHangAfterConnect,
	}
	got := map[fakerouter.Scenario]bool{}
	for _, s := range fakerouter.AllScenarios() {
		got[s] = true
	}
	for _, s := range required {
		if !got[s] {
			t.Errorf("catalogue missing scenario %q", s)
		}
		if !fakerouter.IsValid(s) {
			t.Errorf("scenario %q not reported valid", s)
		}
	}
	if fakerouter.IsValid(fakerouter.Scenario("no_such_scenario")) {
		t.Error("unknown scenario reported valid")
	}
}

func TestNonStreamOKReturnsCompletionWithUsage(t *testing.T) {
	srv := start(t, fakerouter.Options{Scenario: fakerouter.ScenarioNonStreamOK})
	resp := post(t, srv, `{"model":"gpt-x","messages":[{"role":"user","content":"hi"}]}`)

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("content-type = %q", ct)
	}
	body := decode(t, readBody(t, resp))
	if body["object"] != "chat.completion" {
		t.Errorf("object = %v", body["object"])
	}
	usage, _ := body["usage"].(map[string]any)
	if usage == nil || usage["total_tokens"].(float64) <= 0 {
		t.Errorf("usage = %v, want positive total_tokens", body["usage"])
	}
}

func readSSELines(t *testing.T, body io.Reader) []string {
	t.Helper()
	var lines []string
	sc := bufio.NewScanner(body)
	for sc.Scan() {
		if sc.Text() != "" {
			lines = append(lines, sc.Text())
		}
	}
	return lines
}

func TestStreamWithUsageEndsWithUsageChunkAndDone(t *testing.T) {
	srv := start(t, fakerouter.Options{Scenario: fakerouter.ScenarioStreamOKWithUsage})
	resp := post(t, srv, `{"model":"gpt-x","stream":true,"stream_options":{"include_usage":true}}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Errorf("content-type = %q", ct)
	}
	lines := readSSELines(t, resp.Body)
	if len(lines) == 0 {
		t.Fatal("no SSE lines")
	}
	if lines[len(lines)-1] != "data: [DONE]" {
		t.Errorf("last line = %q, want data: [DONE]", lines[len(lines)-1])
	}
	usageChunk := decode(t, strings.TrimPrefix(lines[len(lines)-2], "data: "))
	choices, _ := usageChunk["choices"].([]any)
	if usageChunk["object"] != "chat.completion.chunk" || len(choices) != 0 || usageChunk["usage"] == nil {
		t.Errorf("usage chunk = %v, want completion chunk with choices:[] and usage", usageChunk)
	}
}

func TestStreamWithoutUsageOmitsUsageChunk(t *testing.T) {
	srv := start(t, fakerouter.Options{Scenario: fakerouter.ScenarioStreamOKNoUsage})
	resp := post(t, srv, `{"model":"gpt-x","stream":true}`)
	lines := readSSELines(t, resp.Body)
	for _, l := range lines {
		if strings.Contains(l, `"usage":{`) {
			t.Fatalf("unexpected usage chunk in %q", l)
		}
	}
	if lines[len(lines)-1] != "data: [DONE]" {
		t.Errorf("last line = %q", lines[len(lines)-1])
	}
}

func TestStreamMidErrorEndsWithErrorFrameAndNoDone(t *testing.T) {
	srv := start(t, fakerouter.Options{Scenario: fakerouter.ScenarioStreamMidErrorFrame})
	resp := post(t, srv, `{"model":"gpt-x","stream":true}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	lines := readSSELines(t, resp.Body)
	last := lines[len(lines)-1]
	if last == "data: [DONE]" {
		t.Fatal("must not send [DONE] after mid-stream error")
	}
	frame := decode(t, strings.TrimPrefix(last, "data: "))
	errObj, _ := frame["error"].(map[string]any)
	if errObj == nil || errObj["code"] == nil {
		t.Fatalf("last frame = %v, want error envelope", frame)
	}
}

func TestStreamAbruptCloseHasNoErrorFrameAndNoDone(t *testing.T) {
	srv := start(t, fakerouter.Options{Scenario: fakerouter.ScenarioStreamAbruptClose})
	resp := post(t, srv, `{"model":"gpt-x","stream":true}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	// The close aborts the read with an unexpected EOF; the bytes delivered
	// before the close are what matter (no error frame, no [DONE]).
	body, _ := io.ReadAll(resp.Body)
	if strings.Contains(string(body), `"error"`) {
		t.Errorf("abrupt close must not carry an error frame: %q", body)
	}
	if strings.Contains(string(body), "[DONE]") {
		t.Errorf("abrupt close must not carry [DONE]: %q", body)
	}
}

func TestStatusScenarios(t *testing.T) {
	cases := []struct {
		scenario fakerouter.Scenario
		status   int
		code     string
	}{
		{fakerouter.ScenarioBadRequestKnownCode, http.StatusBadRequest, "context_length_exceeded"},
		{fakerouter.ScenarioBadRequestUnknownCode, http.StatusBadRequest, "some_vendor_error"},
		{fakerouter.ScenarioUnauthorized, http.StatusUnauthorized, ""},
		{fakerouter.ScenarioForbidden, http.StatusForbidden, ""},
		{fakerouter.ScenarioNotFound, http.StatusNotFound, ""},
		{fakerouter.ScenarioRateLimited, http.StatusTooManyRequests, "rate_limit_exceeded"},
		{fakerouter.ScenarioInternalServerError, http.StatusInternalServerError, ""},
		{fakerouter.ScenarioBadGateway, http.StatusBadGateway, ""},
		{fakerouter.ScenarioServiceUnavailable, http.StatusServiceUnavailable, ""},
		{fakerouter.ScenarioGatewayTimeout, http.StatusGatewayTimeout, ""},
	}
	for _, tc := range cases {
		t.Run(string(tc.scenario), func(t *testing.T) {
			srv := start(t, fakerouter.Options{Scenario: tc.scenario})
			resp := post(t, srv, `{"model":"gpt-x"}`)
			if resp.StatusCode != tc.status {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tc.status)
			}
			body := decode(t, readBody(t, resp))
			env, _ := body["error"].(map[string]any)
			if env == nil {
				t.Fatalf("body = %v, want error envelope", body)
			}
			if tc.code != "" && env["code"] != tc.code {
				t.Errorf("code = %v, want %q", env["code"], tc.code)
			}
			if tc.scenario == fakerouter.ScenarioRateLimited {
				if ra := resp.Header.Get("Retry-After"); ra == "" || ra == "0" {
					t.Errorf("Retry-After = %q, want positive", ra)
				}
			}
		})
	}
}

func TestRecordsRequestsForAssertions(t *testing.T) {
	h := fakerouter.New(fakerouter.Options{Scenario: fakerouter.ScenarioNonStreamOK})
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/chat/completions",
		strings.NewReader(`{"model":"gpt-x","stream":false}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer sk-test")
	req.Header.Set("x-request-id", "req_01ABC")
	req.Header.Set("traceparent", "00-trace-span-01")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	recs := h.Requests()
	if len(recs) != 1 {
		t.Fatalf("recorded %d requests, want 1", len(recs))
	}
	rec := recs[0]
	if rec.Method != http.MethodPost || rec.Path != "/v1/chat/completions" {
		t.Errorf("rec = %s %s", rec.Method, rec.Path)
	}
	if rec.Headers.Get("Authorization") != "Bearer sk-test" {
		t.Errorf("Authorization not recorded: %q", rec.Headers.Get("Authorization"))
	}
	if rec.Headers.Get("X-Request-Id") != "req_01ABC" {
		t.Errorf("x-request-id = %q", rec.Headers.Get("X-Request-Id"))
	}
	if rec.Headers.Get("Traceparent") != "00-trace-span-01" {
		t.Errorf("traceparent = %q", rec.Headers.Get("Traceparent"))
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body, &body); err != nil {
		t.Fatalf("recorded body: %v", err)
	}
	if body["model"] != "gpt-x" {
		t.Errorf("recorded model = %v", body["model"])
	}
}

func TestSlowFirstByteDelaysHeaders(t *testing.T) {
	srv := start(t, fakerouter.Options{
		Scenario: fakerouter.ScenarioSlowFirstByte,
		Delay:    120 * time.Millisecond,
	})
	started := time.Now()
	resp := post(t, srv, `{"model":"gpt-x"}`)
	if elapsed := time.Since(started); elapsed < 100*time.Millisecond {
		t.Errorf("headers arrived after %v, want >= 100ms", elapsed)
	}
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d", resp.StatusCode)
	}
}

func TestIdleBetweenChunksPausesMidStream(t *testing.T) {
	srv := start(t, fakerouter.Options{
		Scenario: fakerouter.ScenarioIdleBetweenChunks,
		Delay:    120 * time.Millisecond,
	})
	resp := post(t, srv, `{"model":"gpt-x","stream":true}`)
	reader := bufio.NewReader(resp.Body)
	var firstLine time.Time
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read line: %v", err)
		}
		if strings.HasPrefix(line, "data: ") {
			firstLine = time.Now()
			break
		}
	}
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read second line: %v", err)
		}
		if strings.HasPrefix(line, "data: ") {
			if gap := time.Since(firstLine); gap < 100*time.Millisecond {
				t.Errorf("gap between chunks = %v, want >= 100ms", gap)
			}
			return
		}
	}
}

func TestHangAfterConnectDoesNotRespondBeforeDeadline(t *testing.T) {
	srv := start(t, fakerouter.Options{Scenario: fakerouter.ScenarioHangAfterConnect, Delay: 2 * time.Second})
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/chat/completions",
		strings.NewReader(`{"model":"gpt-x"}`))
	if err != nil {
		t.Fatal(err)
	}
	_, err = srv.Client().Do(req)
	if err == nil {
		t.Fatal("want context deadline exceeded, got a response")
	}
}

func TestParseScenarioRejectsUnknown(t *testing.T) {
	if _, err := fakerouter.ParseScenario("nope"); err == nil {
		t.Error("ParseScenario accepted unknown value")
	}
	if s, err := fakerouter.ParseScenario("non_stream_ok"); err != nil || s != fakerouter.ScenarioNonStreamOK {
		t.Errorf("ParseScenario(non_stream_ok) = %v, %v", s, err)
	}
}

func TestStreamChunksShareIDCreatedAndModel(t *testing.T) {
	srv := start(t, fakerouter.Options{Scenario: fakerouter.ScenarioStreamOKWithUsage, Chunks: []string{"", "Hel", "lo", "!"}})
	resp := post(t, srv, `{"model":"gpt-x","stream":true,"stream_options":{"include_usage":true}}`)
	lines := readSSELines(t, resp.Body)
	var id, model string
	var created float64
	seen := false
	var content string
	for _, l := range lines {
		if l == "data: [DONE]" || strings.Contains(l, `"error"`) {
			continue
		}
		frame := decode(t, strings.TrimPrefix(l, "data: "))
		frameID, frameModel := frame["id"].(string), frame["model"].(string)
		frameCreated, _ := frame["created"].(float64)
		if !seen {
			id, model, created, seen = frameID, frameModel, frameCreated, true
		}
		if frameID != id || frameModel != model || frameCreated != created || frameCreated <= 0 {
			t.Errorf("frame %q diverges: id=%s model=%s created=%v (want %s/%s/%v)",
				l, frameID, frameModel, frameCreated, id, model, created)
		}
		if choices, ok := frame["choices"].([]any); ok && len(choices) > 0 {
			delta := choices[0].(map[string]any)["delta"].(map[string]any)
			if s, ok := delta["content"].(string); ok {
				content += s
			}
		}
	}
	if content != "Hello!" {
		t.Errorf("reassembled content = %q, want %q", content, "Hello!")
	}
	if !seen || id == "" || model != "gpt-x" {
		t.Errorf("missing stream identity: id=%q created=%v model=%q", id, created, model)
	}
}

func TestHangAfterConnectWithZeroDelayHangsUntilClientCancels(t *testing.T) {
	srv := start(t, fakerouter.Options{Scenario: fakerouter.ScenarioHangAfterConnect})
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/chat/completions",
		strings.NewReader(`{"model":"gpt-x"}`))
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	_, err = srv.Client().Do(req)
	if err == nil {
		t.Fatal("want client timeout, got a response")
	}
	if time.Since(started) < 100*time.Millisecond {
		t.Errorf("returned after %v, want hang until cancel", time.Since(started))
	}
}

func TestClosedAddrRefusesDial(t *testing.T) {
	addr, err := fakerouter.ClosedAddr()
	if err != nil {
		t.Fatal(err)
	}
	c := &http.Client{Timeout: time.Second}
	_, err = c.Post("http://"+addr+"/v1/chat/completions", "application/json", strings.NewReader(`{}`))
	if err == nil {
		t.Fatal("want dial error, got a response")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "refused") {
		t.Errorf("err = %v, want connection refused", err)
	}
}
