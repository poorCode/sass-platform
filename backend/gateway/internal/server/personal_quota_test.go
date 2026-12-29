package server_test

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/gateway/internal/config"
	"github.com/poorCode/sass-platform/backend/internal/apikey"
	"github.com/poorCode/sass-platform/backend/internal/metering"
	"github.com/poorCode/sass-platform/backend/internal/metrics"
	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
	"github.com/poorCode/sass-platform/backend/internal/testutil/fakerouter"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// The personal quota gateway tests use gpt-x priced at $1/1M input and $2/1M
// output (1 pt = 1 USD), multiplier 1.000000 unless overridden, and the
// default fake Router usage of 10 prompt + 5 completion tokens = 15 total:
//
//	input estimate: "Hello there" (11 bytes, gpt-x uses the bytes/4 fallback) = 3 tokens
//	reserve (max_completion_tokens 64): 3 * 1 + 64 * 2 = 131 micro-pt list
//	actual (10 in, 5 out):              10 * 1 + 5 * 2 = 20 micro-pt list
const (
	pqReservePT = 131
	pqActualPT  = 20
)

// seedPricing inserts a current price version for modelID and sets the model's
// pt multiplier. Call it before startFullServer (inside an opt) so the initial
// catalog snapshot carries the price and multiplier.
func seedPricing(t *testing.T, fe *fullEnv, modelID string, multiplierMicro int64) {
	t.Helper()
	if _, err := fe.db.Exec(`INSERT INTO model_prices (id, model_id, input_price, output_price, effective_from) VALUES ($1, $2, 1000000, 2000000, $3)`,
		"mpx_pq_"+modelID, modelID, time.Unix(1700000000, 0).UTC()); err != nil {
		t.Fatalf("seed model price: %v", err)
	}
	if _, err := fe.db.Exec(`UPDATE models SET pt_multiplier_micro = $1 WHERE id = $2`, multiplierMicro, modelID); err != nil {
		t.Fatalf("set pt multiplier: %v", err)
	}
}

// withPricing returns a startFullServer option that seeds the given pricing
// before the gateway bootstraps its catalog snapshot.
func withPricing(t *testing.T, modelID string, multiplierMicro int64) func(*config.Config, *fullEnv) {
	t.Helper()
	return func(_ *config.Config, fe *fullEnv) { seedPricing(t, fe, modelID, multiplierMicro) }
}

// setPersonalQuota writes a member's personal_quotas row and invalidates the
// gateway config cache (as PATCH /members/:id/personal-quota does).
func setPersonalQuota(t *testing.T, e *fullEnv, pk personalKey, monthlyMicro int64) {
	t.Helper()
	if _, err := e.db.Exec(`INSERT INTO personal_quotas (org_id, user_id, monthly_pt_micro, updated_by)
		VALUES ($1, $2, $3, 'usr_admin')
		ON CONFLICT (org_id, user_id) DO UPDATE SET monthly_pt_micro = EXCLUDED.monthly_pt_micro, updated_by = EXCLUDED.updated_by, updated_at = now()`,
		e.orgID, pk.userID, monthlyMicro); err != nil {
		t.Fatalf("set personal quota: %v", err)
	}
	apikey.NewGatewayCache(nil, e.rds).InvalidatePersonalQuota(context.Background(), e.orgID, pk.userID)
}

// waitPersonalCounter polls the member's personal pt counter (current UTC
// month, matching the Redis TIME clock used by the Lua script) until it equals
// want.
func waitPersonalCounter(t *testing.T, e *fullEnv, userID string, want int64) {
	t.Helper()
	key := ratelimit.PersonalQuotaKey(e.orgID, userID, time.Now().UTC())
	deadline := time.Now().Add(2 * time.Second)
	var last string
	for {
		v, err := e.rds.GetCtx(context.Background(), key)
		if err != nil {
			t.Fatalf("get %s: %v", key, err)
		}
		last = v
		if v == "" && want == 0 {
			return
		}
		if v != "" {
			if n, err := strconv.ParseInt(v, 10, 64); err == nil && n == want {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("personal counter %s = %q, want %d", key, last, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func personalCounterKeyExists(t *testing.T, e *fullEnv, userID string) bool {
	t.Helper()
	key := ratelimit.PersonalQuotaKey(e.orgID, userID, time.Now().UTC())
	exists, err := e.rds.ExistsCtx(context.Background(), key)
	if err != nil {
		t.Fatalf("EXISTS %s: %v", key, err)
	}
	return exists
}

// T-PQ-02: a Personal API Key request is decided 并发 → RPM → TPM → Project
// 月度 → 个人 pt in one Lua call. When the personal quota is exhausted the
// response is 429 quota_exceeded with x-should-retry: false, no Retry-After /
// retry-after-ms, never 402, a message naming the personal quota + limit
// (distinct from the project monthly message) and project-scoped
// x-ratelimit-* headers; the rejected request produces no UsageEvent.
func TestHTTP_PersonalQuota_ExhaustedRejects429WithPersonalMessage(t *testing.T) {
	routerURL, router := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioNonStreamOK})
	e := startFullServer(t, withRouter(routerURL), withPricing(t, "mdl_active", 1_000_000))
	pk := seedPersonalKey(t, e, "")
	// Quota 100 micro-pt < reservation 131: every call is over budget.
	setPersonalQuota(t, e, pk, 100)

	resp := e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(pk.key))
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429 (%s)", resp.StatusCode, body)
	}
	ev := decodeErr(t, body).Error
	if ev.Code != "quota_exceeded" || ev.Type != "rate_limit_error" || ev.Param != nil {
		t.Fatalf("error = %+v", ev)
	}
	if !strings.Contains(ev.Message, "Personal quota exceeded") || strings.Contains(ev.Message, "Monthly token quota") {
		t.Errorf("message = %q, want the personal quota dimension, not the project monthly quota", ev.Message)
	}
	if !strings.Contains(ev.Message, "personal quota limit is 0.0001 pt") {
		t.Errorf("message = %q, want the personal quota limit (100 micro-pt = 0.0001 pt)", ev.Message)
	}
	if got := resp.Header.Get("x-should-retry"); got != "false" {
		t.Errorf("x-should-retry = %q, want false", got)
	}
	for _, h := range []string{"Retry-After", "retry-after-ms"} {
		if got := resp.Header.Get(h); got != "" {
			t.Errorf("personal quota_exceeded must not carry %s, got %q", h, got)
		}
	}
	// x-ratelimit-* stay Project-scoped (project default 600 RPM / 200000 TPM).
	if got := resp.Header.Get("x-ratelimit-limit-requests"); got != "600" {
		t.Errorf("x-ratelimit-limit-requests = %q, want project default 600", got)
	}
	if got := resp.Header.Get("x-ratelimit-limit-tokens"); got != "200000" {
		t.Errorf("x-ratelimit-limit-tokens = %q, want project default 200000", got)
	}
	if resp.Header.Get("x-request-id") == "" {
		t.Error("missing x-request-id on 429")
	}

	// Rejected before forwarding: no Router call, no UsageEvent, no personal
	// counter increment.
	if n := len(router.Requests()); n != 0 {
		t.Errorf("router received %d requests, want 0 for a rejected request", n)
	}
	rec := waitEvent(t, e, resp.Header.Get("x-request-id"))
	if rec.UsageEvent != nil || rec.CallRecord.Metered {
		t.Fatalf("rejected request produced a usage event: %+v", rec)
	}
	if rec.CallRecord.ErrorCode == nil || *rec.CallRecord.ErrorCode != "quota_exceeded" {
		t.Fatalf("rejected call record error = %v", rec.CallRecord.ErrorCode)
	}
	time.Sleep(50 * time.Millisecond)
	if personalCounterKeyExists(t, e, pk.userID) {
		t.Error("rejected personal request created a personal counter key")
	}
}

// T-PQ-02: the project monthly quota dimension still precedes the personal
// dimension and keeps its own error message.
func TestHTTP_PersonalQuota_ProjectMonthlyRejectionPrecedesPersonal(t *testing.T) {
	routerURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioNonStreamOK})
	e := startFullServer(t, withRouter(routerURL), withPricing(t, "mdl_active", 1_000_000))
	pk := seedPersonalKey(t, e, "")
	setPersonalQuota(t, e, pk, 1)

	// Project monthly quota 0 (hard stop) + exhausted personal quota 1: the
	// project monthly dimension is checked first.
	if _, err := e.db.Exec(`INSERT INTO quotas (org_id, project_id, rpm, tpm, concurrency, monthly_token_quota)
		VALUES ($1, $2, 100, 1000000, 10, 0)`, e.orgID, e.projID); err != nil {
		t.Fatal(err)
	}
	if _, err := ratelimit.BumpCatalogVersion(t.Context(), e.rds); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		resp := e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(pk.key))
		body := readBody(t, resp)
		// Wait until the refreshed project quota is live (RPM 100) before
		// asserting which dimension rejected: before the snapshot refresh the
		// project quota is still the default and the personal dimension wins.
		if resp.StatusCode == http.StatusTooManyRequests && resp.Header.Get("x-ratelimit-limit-requests") == "100" {
			ev := decodeErr(t, body).Error
			if ev.Code != "quota_exceeded" {
				t.Fatalf("code = %q, want quota_exceeded", ev.Code)
			}
			if !strings.Contains(ev.Message, "Monthly token quota exceeded") || strings.Contains(ev.Message, "Personal") {
				t.Fatalf("project rejection message changed: %q", ev.Message)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("project quota change never became effective: status=%d headers=%v body=%s", resp.StatusCode, resp.Header, body)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// T-PQ-03: reservation = input estimate + min(max_completion_tokens, model max
// output) costed with the current price and pt multiplier; release corrects
// the personal counter by actual pt - reserved pt (negative delta here). The
// actual pt matches the shared ledger rule (T-PQ-10): 10 in @ $1/1M +
// 5 out @ $2/1M = 20 micro list, × 1.5 = 30 micro-pt.
func TestHTTP_PersonalQuota_ReserveAndReleaseCorrection(t *testing.T) {
	routerURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioNonStreamOK})
	e := startFullServer(t, withRouter(routerURL), withPricing(t, "mdl_active", 1_500_000))
	pk := seedPersonalKey(t, e, "")
	setPersonalQuota(t, e, pk, 200_000_000)

	resp := e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(pk.key))
	if body := readBody(t, resp); resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.StatusCode, body)
	}
	ev := waitEvent(t, e, resp.Header.Get("x-request-id"))
	if ev.UsageEvent == nil || ev.UsageEvent.InputTokens != 10 || ev.UsageEvent.OutputTokens != 5 {
		t.Fatalf("usage event = %+v", ev.UsageEvent)
	}
	// Reserve 131 * 1.5 = 196.5 -> 197; actual 20 * 1.5 = 30.
	waitPersonalCounter(t, e, pk.userID, 30)
}

// T-PQ-02: a 不扣预算模型 (pt multiplier 0) skips the personal quota check
// entirely: calls succeed with an exhausted personal quota and never touch
// the personal counter.
func TestHTTP_PersonalQuota_NonBudgetModelSkipsCheck(t *testing.T) {
	routerURL, router := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioNonStreamOK})
	e := startFullServer(t, withRouter(routerURL), withPricing(t, "mdl_active", 0))
	pk := seedPersonalKey(t, e, "")
	// Explicit 0 quota forbids every budget model call.
	setPersonalQuota(t, e, pk, 0)

	resp := e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(pk.key))
	if body := readBody(t, resp); resp.StatusCode != http.StatusOK {
		t.Fatalf("non-budget model with exhausted personal quota: status = %d body = %s", resp.StatusCode, body)
	}
	if n := len(router.Requests()); n != 1 {
		t.Fatalf("router received %d requests, want 1", n)
	}
	ev := waitEvent(t, e, resp.Header.Get("x-request-id"))
	if ev.UsageEvent == nil || ev.UsageEvent.ModelName != "gpt-x" {
		t.Fatalf("usage event = %+v", ev.UsageEvent)
	}
	time.Sleep(50 * time.Millisecond)
	if personalCounterKeyExists(t, e, pk.userID) {
		t.Error("non-budget model call touched the personal counter")
	}
}

// T-PQ-02: with a pt multiplier of 1 and an exhausted personal quota the same
// model is rejected, proving the non-budget test is meaningful.
func TestHTTP_PersonalQuota_BudgetModelWithZeroQuotaRejected(t *testing.T) {
	routerURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioNonStreamOK})
	e := startFullServer(t, withRouter(routerURL), withPricing(t, "mdl_active", 1_000_000))
	pk := seedPersonalKey(t, e, "")
	setPersonalQuota(t, e, pk, 0)

	resp := e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(pk.key))
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429 (%s)", resp.StatusCode, body)
	}
	ev := decodeErr(t, body).Error
	if ev.Code != "quota_exceeded" || !strings.Contains(ev.Message, "personal quota limit is 0 pt") {
		t.Fatalf("error = %+v, want personal quota limit 0 pt", ev)
	}
}

// T-PQ-03: a streaming request with a usage chunk corrects the personal
// counter to actual pt; an interrupted/estimated stream (no usage chunk) uses
// the estimated tokens from the same pt rule.
func TestHTTP_PersonalQuota_StreamingAndEstimatedRelease(t *testing.T) {
	t.Run("stream with usage chunk", func(t *testing.T) {
		routerURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioStreamOKWithUsage})
		e := startFullServer(t, withRouter(routerURL), withPricing(t, "mdl_active", 1_000_000))
		pk := seedPersonalKey(t, e, "")
		setPersonalQuota(t, e, pk, 200_000_000)

		resp := e.do(http.MethodPost, "/v1/chat/completions", streamChatBody("gpt-x", nil), authHeader(pk.key))
		if body := readBody(t, resp); resp.StatusCode != http.StatusOK {
			t.Fatalf("stream status = %d body = %s", resp.StatusCode, body)
		}
		waitEvent(t, e, resp.Header.Get("x-request-id"))
		waitPersonalCounter(t, e, pk.userID, pqActualPT)
	})

	t.Run("estimated stream without usage chunk corrects to estimated pt", func(t *testing.T) {
		routerURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioStreamOKNoUsage})
		e := startFullServer(t, withRouter(routerURL), withPricing(t, "mdl_active", 1_000_000))
		pk := seedPersonalKey(t, e, "")
		setPersonalQuota(t, e, pk, 200_000_000)

		resp := e.do(http.MethodPost, "/v1/chat/completions", streamChatBody("gpt-x", nil), authHeader(pk.key))
		if body := readBody(t, resp); resp.StatusCode != http.StatusOK {
			t.Fatalf("stream status = %d body = %s", resp.StatusCode, body)
		}
		ev := waitEvent(t, e, resp.Header.Get("x-request-id"))
		if ev.UsageEvent == nil || !ev.UsageEvent.Estimated {
			t.Fatalf("usage event = %+v, want estimated", ev.UsageEvent)
		}
		// The estimated event tokens are costed with the same rule as the
		// ledger: input tokens × $1/1M + output tokens × $2/1M (micro-pt;
		// multiplier 1.000000). The counter must equal that (reserve 131 ->
		// negative delta release).
		want := ev.UsageEvent.InputTokens*1 + ev.UsageEvent.OutputTokens*2
		if want <= 0 || want >= pqReservePT {
			t.Fatalf("unexpected estimated pt %d (usage %+v), want a negative-delta release below reserve %d", want, ev.UsageEvent, pqReservePT)
		}
		waitPersonalCounter(t, e, pk.userID, want)
	})
}

// T-PQ-03: personal quota changes take effect immediately (console-api deletes
// the config cache key after commit); lowering the quota rejects new requests
// without interrupting an in-flight one (the in-flight release still applies).
func TestHTTP_PersonalQuota_ConfigCacheInvalidationAndInFlight(t *testing.T) {
	// A slow first-byte router lets us lower the quota while a request is in
	// flight, then let it complete.
	routerURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioSlowFirstByte, Delay: 300 * time.Millisecond})
	e := startFullServer(t, withRouter(routerURL), withPricing(t, "mdl_active", 1_000_000))
	pk := seedPersonalKey(t, e, "")
	setPersonalQuota(t, e, pk, 1_000_000)

	type result struct {
		status int
		body   string
		reqID  string
	}
	done := make(chan result, 1)
	go func() {
		resp := e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(pk.key))
		b := readBody(t, resp)
		done <- result{status: resp.StatusCode, body: string(b), reqID: resp.Header.Get("x-request-id")}
	}()

	// Wait until the in-flight request has acquired its lease (personal
	// counter reserved), then lower the quota below the in-flight reservation
	// and invalidate the cache.
	pkey := ratelimit.PersonalQuotaKey(e.orgID, pk.userID, time.Now().UTC())
	waitDeadline := time.Now().Add(2 * time.Second)
	for {
		exists, err := e.rds.ExistsCtx(t.Context(), pkey)
		if err != nil {
			t.Fatalf("EXISTS %s: %v", pkey, err)
		}
		if exists {
			break
		}
		if time.Now().After(waitDeadline) {
			t.Fatal("in-flight request never reserved personal pt")
		}
		time.Sleep(5 * time.Millisecond)
	}
	setPersonalQuota(t, e, pk, 1)

	// A new request is rejected immediately with the new lower limit.
	resp := e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(pk.key))
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("new request after lowering quota: status = %d body = %s", resp.StatusCode, body)
	}
	if ev := decodeErr(t, body).Error; !strings.Contains(ev.Message, "personal quota limit is 0.000001 pt") {
		t.Errorf("message = %q, want the new lower limit", ev.Message)
	}

	// The in-flight request still completes with 200 and releases normally,
	// correcting the counter to its actual pt (20) — the lowered quota does
	// not interrupt it.
	r := <-done
	if r.status != http.StatusOK {
		t.Fatalf("in-flight request interrupted by quota decrease: status = %d body = %s", r.status, r.body)
	}
	ev := waitEvent(t, e, r.reqID)
	if ev.UsageEvent == nil || ev.UsageEvent.Status != metering.StatusSuccess {
		t.Fatalf("in-flight usage event = %+v", ev.UsageEvent)
	}
	waitPersonalCounter(t, e, pk.userID, pqActualPT)

	// Raising the quota takes effect immediately too (cache invalidated).
	setPersonalQuota(t, e, pk, 5_000_000)
	resp = e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(pk.key))
	if body := readBody(t, resp); resp.StatusCode != http.StatusOK {
		t.Fatalf("after raising quota: status = %d body = %s", resp.StatusCode, body)
	}
	waitEvent(t, e, resp.Header.Get("x-request-id"))
}

// T-PQ-03: Redis unavailable fails open for the personal dimension too: a
// personal key request is allowed (auth falls back to PG) and the fail-open
// metric increments.
func TestHTTP_PersonalQuota_RedisDownFailsOpen(t *testing.T) {
	routerURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioNonStreamOK})
	down := closedRedisAddr(t)
	e := startFullServer(t, withRouter(routerURL), withPricing(t, "mdl_active", 1_000_000), func(c *config.Config, fe *fullEnv) {
		c.Redis = redis.RedisConf{Host: down, Type: "node", NonBlock: true, PingTimeout: 100 * time.Millisecond}
	})
	pk := seedPersonalKey(t, e, "")
	// No personal_quotas row: default 200 pt. With Redis down the limiter must
	// fail open and allow the request.
	before := testutil.ToFloat64(metrics.Default().GatewayRateLimitFailOpen)
	resp := e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(pk.key))
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 (fail-open must allow the request): %s", resp.StatusCode, body)
	}
	after := testutil.ToFloat64(metrics.Default().GatewayRateLimitFailOpen)
	if after != before+1 {
		t.Fatalf("gateway_ratelimit_fail_open_total = %v, want %v (incremented once)", after, before+1)
	}
}

// T-PQ-02: a Project API Key is unaffected by the personal dimension: even
// with a member's personal quota of 0, project-key calls are allowed and no
// personal counter key is created.
func TestHTTP_PersonalQuota_ProjectKeyUnaffected(t *testing.T) {
	routerURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioNonStreamOK})
	e := startFullServer(t, withRouter(routerURL), withPricing(t, "mdl_active", 1_000_000))
	pk := seedPersonalKey(t, e, "")
	setPersonalQuota(t, e, pk, 0)

	resp := e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(e.key))
	if body := readBody(t, resp); resp.StatusCode != http.StatusOK {
		t.Fatalf("project key call: status = %d body = %s", resp.StatusCode, body)
	}
	waitEvent(t, e, resp.Header.Get("x-request-id"))
	time.Sleep(50 * time.Millisecond)
	if personalCounterKeyExists(t, e, pk.userID) {
		t.Error("project key call touched the member's personal counter")
	}
}

// T-PQ-10 (reservation at the gateway seam): the pt reservation uses the
// explicit max_completion_tokens when given and the model's max_output_tokens
// when omitted. gpt-x has model max_output_tokens 4096:
//
//	explicit 64: 3 + 64 * 2 = 131 micro-pt
//	default:     3 + 4096 * 2 = 8195 micro-pt
//
// With a quota of 500 micro-pt the explicit request fits while the default
// reservation is rejected.
func TestHTTP_PersonalQuota_ReservationUsesMaxCompletionTokensOrDefault(t *testing.T) {
	routerURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioNonStreamOK})
	e := startFullServer(t, withRouter(routerURL), withPricing(t, "mdl_active", 1_000_000))
	pk := seedPersonalKey(t, e, "")
	setPersonalQuota(t, e, pk, 500)

	// Default (no max_completion_tokens): reserve 8195 > 500 -> rejected.
	noMax := chatBody("gpt-x")
	delete(noMax, "max_completion_tokens")
	resp := e.do(http.MethodPost, "/v1/chat/completions", noMax, authHeader(pk.key))
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("default max output: status = %d, want 429 (%s)", resp.StatusCode, body)
	}
	if ev := decodeErr(t, body).Error; !strings.Contains(ev.Message, "personal quota limit is 0.0005 pt") {
		t.Errorf("message = %q, want personal quota limit 0.0005 pt", ev.Message)
	}

	// Explicit max_completion_tokens 64: reserve 131 <= 500 -> allowed, then
	// released to actual 20.
	resp = e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(pk.key))
	if body := readBody(t, resp); resp.StatusCode != http.StatusOK {
		t.Fatalf("explicit max_completion_tokens: status = %d body = %s", resp.StatusCode, body)
	}
	waitEvent(t, e, resp.Header.Get("x-request-id"))
	waitPersonalCounter(t, e, pk.userID, pqActualPT)

	// Above the model cap (max_completion_tokens 100000) is capped at 4096:
	// reserve 8195 -> rejected again since 20 + 8195 > 500.
	capped := chatBody("gpt-x")
	capped["max_completion_tokens"] = 100000
	resp = e.do(http.MethodPost, "/v1/chat/completions", capped, authHeader(pk.key))
	body = readBody(t, resp)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("capped max_completion_tokens: status = %d, want 429 (%s)", resp.StatusCode, body)
	}
}

// T-PQ-03: an interrupted stream without an upstream usage chunk (abrupt
// close) is metered with estimated usage; the personal counter is corrected to
// the estimated pt (reserve 131 -> estimated actual), not left at the
// reservation.
func TestHTTP_PersonalQuota_InterruptedStreamEstimatedRelease(t *testing.T) {
	routerURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioStreamAbruptClose})
	e := startFullServer(t, withRouter(routerURL), withPricing(t, "mdl_active", 1_000_000))
	pk := seedPersonalKey(t, e, "")
	setPersonalQuota(t, e, pk, 200_000_000)

	resp := e.do(http.MethodPost, "/v1/chat/completions", streamChatBody("gpt-x", nil), authHeader(pk.key))
	_ = readBody(t, resp)
	reqID := resp.Header.Get("x-request-id")
	ev := waitEvent(t, e, reqID)
	if ev.UsageEvent == nil || ev.UsageEvent.Status != metering.StatusInterrupted || !ev.UsageEvent.Estimated {
		t.Fatalf("usage event = %+v, want interrupted estimated", ev.UsageEvent)
	}
	// Estimated tokens costed with the same rule: input*1 + output*2 micro-pt.
	want := ev.UsageEvent.InputTokens*1 + ev.UsageEvent.OutputTokens*2
	if want <= 0 || want >= pqReservePT {
		t.Fatalf("unexpected estimated pt %d (usage %+v), want a negative-delta release", want, ev.UsageEvent)
	}
	waitPersonalCounter(t, e, pk.userID, want)
}
