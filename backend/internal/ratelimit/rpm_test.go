package ratelimit_test

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
)

// T-QL-03: RPM is an exact ZSET sliding window (member=request_id, score=ms
// timestamp from Redis TIME); members outside the window are pruned;
// remaining/reset headers (Go duration strings) agree with Retry-After /
// retry-after-ms; Retry-After is the time until the oldest slot frees.
func TestRPM_SlidingWindowAndHeaders(t *testing.T) {
	t.Parallel()

	t.Run("ZSET member and score, remaining and reset headers", func(t *testing.T) {
		rds := sharedRDS(t)
		pid := newProjectID(t)
		cleanupProject(t, rds, pid)
		q := ratelimit.Quota{RPM: 2, TPM: 1000000, Concurrency: 10, MonthlyTokenQuota: 1000000}
		l := ratelimit.New(rds, staticQuota(q), ratelimit.Config{})
		ctx := context.Background()

		r1 := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 1})
		if !r1.Allowed {
			t.Fatalf("r1 rejected: %s", r1.Dimension)
		}
		// The first request must report remaining = limit - 1 and a reset
		// close to the 60s window.
		if r1.RemainingRequests != 1 {
			t.Errorf("r1 remaining = %d, want 1", r1.RemainingRequests)
		}
		if r1.ResetRequestsMs <= 55000 || r1.ResetRequestsMs > 60000 {
			t.Errorf("r1 reset = %dms, want ~60s", r1.ResetRequestsMs)
		}
		h1 := r1.RateLimitHeaders()
		if h1["x-ratelimit-limit-requests"] != "2" || h1["x-ratelimit-remaining-requests"] != "1" {
			t.Errorf("r1 headers = %v", h1)
		}
		if got := h1["x-ratelimit-reset-requests"]; got != "1m0s" && got != "59s" {
			t.Errorf("x-ratelimit-reset-requests = %q, want 1m0s/59s", got)
		}
		// The second request leaves 0 remaining.
		r2 := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 1})
		if !r2.Allowed {
			t.Fatalf("r2 rejected: %s", r2.Dimension)
		}
		if r2.RemainingRequests != 0 {
			t.Errorf("r2 remaining = %d, want 0", r2.RemainingRequests)
		}
		if n := redisZCard(t, rds, ratelimit.RPMKey(pid)); n != 2 {
			t.Fatalf("RPM ZSET size = %d, want 2", n)
		}
		// Third is rejected.
		r3 := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 1})
		if r3.Allowed || r3.Dimension != ratelimit.DimensionRPM {
			t.Fatalf("r3 = allowed=%v dim=%s, want rpm", r3.Allowed, r3.Dimension)
		}
		if r3.RemainingRequests != 0 {
			t.Errorf("r3 remaining = %d, want 0", r3.RemainingRequests)
		}
		if r3.ResetRequestsMs <= 0 || r3.ResetRequestsMs > 60000 {
			t.Errorf("r3 reset = %dms, want in (0, 60000]", r3.ResetRequestsMs)
		}
		h3 := r3.Headers()
		if h3["x-ratelimit-limit-requests"] != "2" || h3["x-ratelimit-remaining-requests"] != "0" {
			t.Errorf("r3 request headers = %v", h3)
		}
		// Consistency: Retry-After (rounded seconds, min 1) and reset-requests
		// (Go duration rounded to seconds) describe the same wait, and
		// retry-after-ms equals the reset in ms.
		resetSec := ratelimit.RetryAfterSeconds(r3.ResetRequestsMs)
		if h3["Retry-After"] != strconv.Itoa(resetSec) {
			t.Errorf("Retry-After = %q, want %d (from reset %dms)", h3["Retry-After"], resetSec, r3.ResetRequestsMs)
		}
		if h3["x-ratelimit-reset-requests"] != (time.Duration(resetSec) * time.Second).String() {
			t.Errorf("reset-requests = %q, want %v", h3["x-ratelimit-reset-requests"], time.Duration(resetSec)*time.Second)
		}
		if h3["retry-after-ms"] != strconv.FormatInt(r3.ResetRequestsMs, 10) {
			t.Errorf("retry-after-ms = %q, want %d", h3["retry-after-ms"], r3.ResetRequestsMs)
		}
		if h3["x-should-retry"] != "true" {
			t.Errorf("x-should-retry = %q, want true", h3["x-should-retry"])
		}
		// Also assert the ZSET scores are Redis TIME milliseconds (within the
		// last few seconds, not a local fake clock value).
		pairs, err := rds.ZrangeWithScoresCtx(ctx, ratelimit.RPMKey(pid), 0, -1)
		if err != nil {
			t.Fatal(err)
		}
		redisMs, err := rds.DoCtx(ctx, "TIME")
		if err != nil {
			t.Fatal(err)
		}
		parts := redisMs.([]any)
		sec, _ := strconv.ParseInt(parts[0].(string), 10, 64)
		nowMs := sec * 1000
		for _, p := range pairs {
			if p.Score < nowMs-10000 || p.Score > nowMs+10000 {
				t.Errorf("RPM score %d is not Redis TIME ms (~%d)", p.Score, nowMs)
			}
		}
	})

	t.Run("window expiry prunes members and frees slots", func(t *testing.T) {
		rds := sharedRDS(t)
		pid := newProjectID(t)
		cleanupProject(t, rds, pid)
		window := 300 * time.Millisecond
		l := ratelimit.New(rds, staticQuota(ratelimit.Quota{RPM: 1, TPM: 1000000, Concurrency: 10, MonthlyTokenQuota: 1000000}),
			ratelimit.Config{Window: window, SliceDuration: 50 * time.Millisecond})
		r1 := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 1})
		if !r1.Allowed {
			t.Fatalf("r1 rejected: %s", r1.Dimension)
		}
		blocked := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 1})
		if blocked.Allowed || blocked.Dimension != ratelimit.DimensionRPM {
			t.Fatalf("blocked = allowed=%v dim=%s, want rpm", blocked.Allowed, blocked.Dimension)
		}
		if blocked.RetryAfterMs < 1 || blocked.RetryAfterMs > int64(window.Milliseconds()) {
			t.Errorf("RetryAfterMs = %d, want in (0, %d]", blocked.RetryAfterMs, window.Milliseconds())
		}
		// After the window passes, the old member is pruned and a new request
		// is allowed.
		ok := waitFor(t, 3*time.Second, func() bool {
			r := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 1})
			return r.Allowed
		})
		if !ok {
			t.Fatal("RPM slot not freed after window")
		}
		if n := redisZCard(t, rds, ratelimit.RPMKey(pid)); n != 1 {
			t.Errorf("RPM ZSET size = %d after window rollover, want 1 (stale member pruned)", n)
		}
		if ttl := redisPttlMs(t, rds, ratelimit.RPMKey(pid)); ttl <= 0 || ttl > int64(window.Milliseconds())+2000 {
			t.Errorf("RPM key PTTL = %dms, want ~window+margin", ttl)
		}
	})

	t.Run("Retry-After tracks the oldest member release", func(t *testing.T) {
		rds := sharedRDS(t)
		pid := newProjectID(t)
		cleanupProject(t, rds, pid)
		window := 2 * time.Second
		l := ratelimit.New(rds, staticQuota(ratelimit.Quota{RPM: 1, TPM: 1000000, Concurrency: 10, MonthlyTokenQuota: 1000000}),
			ratelimit.Config{Window: window, SliceDuration: 100 * time.Millisecond})
		r1 := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 1})
		if !r1.Allowed {
			t.Fatalf("r1 rejected: %s", r1.Dimension)
		}
		time.Sleep(500 * time.Millisecond)
		blocked := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 1})
		if blocked.Allowed || blocked.Dimension != ratelimit.DimensionRPM {
			t.Fatalf("blocked = allowed=%v dim=%s, want rpm", blocked.Allowed, blocked.Dimension)
		}
		// ~1.5s remaining: retry-after-ms should be close to 1500ms (not the
		// full 2000ms window).
		if blocked.RetryAfterMs < 800 || blocked.RetryAfterMs > 1800 {
			t.Errorf("RetryAfterMs = %d, want ~1500 (oldest member release)", blocked.RetryAfterMs)
		}
	})
}

// TestFormatResetDuration checks the Go duration string format used by
// x-ratelimit-reset-* (e.g. "12s", "6m0s", "1h30m0s").
func TestFormatResetDuration(t *testing.T) {
	t.Parallel()
	cases := []struct {
		ms   int64
		want string
	}{
		{12345, "12s"},
		{12000, "12s"},
		{60000, "1m0s"},
		{360000, "6m0s"},
		{5400000, "1h30m0s"},
		{500, "1s"},
		{0, "1s"},
		{-5, "1s"},
		{59999, "1m0s"},
	}
	for _, tc := range cases {
		if got := ratelimit.FormatResetDuration(tc.ms); got != tc.want {
			t.Errorf("FormatResetDuration(%d) = %q, want %q", tc.ms, got, tc.want)
		}
	}
}
