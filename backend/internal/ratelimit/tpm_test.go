package ratelimit_test

import (
	"context"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/estimator"
	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// T-QL-04: TPM slices — 60×1s slice counters plus rl:tpm:total, reserve on
// entry, reconcile actual - reserved (including negative) at release, error
// bounded by one slice.
func TestTPM_SlicesReserveAndReconcile(t *testing.T) {
	t.Parallel()

	t.Run("reserve increments current slice and total; reconcile applies negative delta", func(t *testing.T) {
		rds := sharedRDS(t)
		pid := newProjectID(t)
		cleanupProject(t, rds, pid)
		q := ratelimit.Quota{RPM: 100, TPM: 1000, Concurrency: 10, MonthlyTokenQuota: 10000}
		l := ratelimit.New(rds, staticQuota(q), ratelimit.Config{})
		ctx := context.Background()

		// Wait for the start of a fresh 1s slice so the acquire and release
		// below land in the same slice (no 1s boundary race between the
		// reserve in the current slice and the reconcile delta).
		for {
			now := redisNowMs(t, rds)
			if now%1000 < 150 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}

		req := newRequestID(t)
		res := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: req, ReserveTokens: 300})
		if !res.Allowed {
			t.Fatalf("rejected: %s", res.Dimension)
		}
		if got := res.RemainingTokens; got != 700 {
			t.Errorf("RemainingTokens = %d, want 700 (after reserving 300)", got)
		}
		// Slice and total carry the reservation; TTL 120s.
		sliceKey := currentTPMSliceKey(t, rds, pid)
		if n := redisInt(t, rds, sliceKey); n != 300 {
			t.Errorf("slice value = %d, want 300", n)
		}
		if n := redisInt(t, rds, ratelimit.TPMTotalKey(pid)); n != 300 {
			t.Errorf("tpm total = %d, want 300", n)
		}
		if ttl := redisPttlMs(t, rds, sliceKey); ttl <= 0 || ttl > 120000 || ttl < 110000 {
			t.Errorf("slice PTTL = %dms, want ~120s", ttl)
		}
		if ttl := redisPttlMs(t, rds, ratelimit.TPMTotalKey(pid)); ttl <= 0 || ttl > 120000 || ttl < 110000 {
			t.Errorf("tpm total PTTL = %dms, want ~120s", ttl)
		}

		// Reconcile: actual 120 < reserved 300 → delta -180.
		rel, err := res.Lease.Release(ctx, ratelimit.ReleaseUsage{Tokens: 120})
		if err != nil {
			t.Fatalf("Release: %v", err)
		}
		if rel.Delta != -180 {
			t.Errorf("Delta = %d, want -180", rel.Delta)
		}
		if rel.SliceTokens != 120 {
			t.Errorf("SliceTokens = %d, want 120", rel.SliceTokens)
		}
		if rel.TotalTokens != 120 {
			t.Errorf("TotalTokens = %d, want 120", rel.TotalTokens)
		}
		if n := redisInt(t, rds, sliceKey); n != 120 {
			t.Errorf("slice after reconcile = %d, want 120", n)
		}
		if n := redisInt(t, rds, ratelimit.TPMTotalKey(pid)); n != 120 {
			t.Errorf("tpm total after reconcile = %d, want 120", n)
		}
		// Monthly quota tracks the same reserve/reconcile (T-QL-05).
		if n := redisInt(t, rds, ratelimit.MonthlyQuotaKey(pid, time.Now())); n != 120 {
			t.Errorf("monthly after reconcile = %d, want 120", n)
		}

		// A second request sees the reconciled value: 1000 - 120 = 880 left.
		res2 := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 500})
		if !res2.Allowed {
			t.Fatalf("res2 rejected: %s", res2.Dimension)
		}
		if res2.RemainingTokens != 380 {
			t.Errorf("res2 RemainingTokens = %d, want 380", res2.RemainingTokens)
		}
		// Actual 600 > reserved 500 → positive delta +100.
		rel2, err := res2.Lease.Release(ctx, ratelimit.ReleaseUsage{Tokens: 600})
		if err != nil {
			t.Fatal(err)
		}
		if rel2.Delta != 100 || rel2.TotalTokens != 720 {
			t.Errorf("rel2 = %+v, want Delta 100 / TotalTokens 720", rel2)
		}
	})

	t.Run("over-limit rejects with rate_limit_exceeded and earliest token release", func(t *testing.T) {
		rds := sharedRDS(t)
		pid := newProjectID(t)
		cleanupProject(t, rds, pid)
		q := ratelimit.Quota{RPM: 100, TPM: 500, Concurrency: 10, MonthlyTokenQuota: 100000}
		l := ratelimit.New(rds, staticQuota(q), ratelimit.Config{Window: 2 * time.Second, SliceDuration: 100 * time.Millisecond})
		first := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 400})
		if !first.Allowed {
			t.Fatalf("first rejected: %s", first.Dimension)
		}
		time.Sleep(600 * time.Millisecond)
		second := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 200})
		if second.Allowed || second.Dimension != ratelimit.DimensionTPM {
			t.Fatalf("second = allowed=%v dim=%s, want tpm", second.Allowed, second.Dimension)
		}
		e := second.Error()
		if e == nil || e.Code != "rate_limit_exceeded" || e.Status != 429 {
			t.Fatalf("error = %+v, want 429 rate_limit_exceeded", e)
		}
		if !contains(e.Message, "tokens") || !contains(e.Message, "500") {
			t.Errorf("message = %q, want dimension name and limit", e.Message)
		}
		if e.Param != nil {
			t.Errorf("param = %v, want null", *e.Param)
		}
		// Retry-After is the time until the oldest tokens release (~2s window
		// minus 600ms elapsed → ~1.4s), not the full window.
		if second.RetryAfterMs < 900 || second.RetryAfterMs > 1700 {
			t.Errorf("RetryAfterMs = %d, want ~1400", second.RetryAfterMs)
		}
		h := second.Headers()
		if h["retry-after-ms"] == "" || h["Retry-After"] == "" || h["x-should-retry"] != "true" {
			t.Errorf("headers = %v", h)
		}
		if e.RetryAfter != ratelimit.RetryAfterSeconds(second.RetryAfterMs) {
			t.Errorf("error RetryAfter = %d, want %d", e.RetryAfter, ratelimit.RetryAfterSeconds(second.RetryAfterMs))
		}
		// The rejected request reserved nothing.
		if n := redisInt(t, rds, ratelimit.TPMTotalKey(pid)); n != 400 {
			t.Errorf("tpm total = %d, want 400 (no reservation on rejection)", n)
		}
		if n := redisInt(t, rds, ratelimit.MonthlyQuotaKey(pid, time.Now())); n != 400 {
			t.Errorf("monthly = %d, want 400", n)
		}
		// Concurrency and RPM were rolled back for the rejected request.
		if n := redisInt(t, rds, ratelimit.ConcurrencyKey(pid)); n != 1 {
			t.Errorf("concurrency = %d, want 1", n)
		}
		if n := redisZCard(t, rds, ratelimit.RPMKey(pid)); n != 1 {
			t.Errorf("rpm size = %d, want 1", n)
		}
	})

	t.Run("60 slices cover the 60s window and the oldest slice is dropped", func(t *testing.T) {
		rds := sharedRDS(t)
		pid := newProjectID(t)
		cleanupProject(t, rds, pid)
		// Use the default 60×1s layout to assert the slice count/prefix format.
		q := ratelimit.Quota{RPM: 100, TPM: 1000, Concurrency: 10, MonthlyTokenQuota: 100000}
		l := ratelimit.New(rds, staticQuota(q), ratelimit.Config{})
		if got := l.Config().SliceDuration; got != time.Second {
			t.Fatalf("SliceDuration default = %v, want 1s", got)
		}
		// Wait for the start of a fresh 1s slice so the acquire below happens
		// inside the same slice that was seeded (no boundary race).
		for {
			now := redisNowMs(t, rds)
			if now%1000 < 150 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		// Seed 60 historical slices: the current one and the previous 59.
		now := redisNowMs(t, rds)
		curSlice := now / 1000
		ctx := context.Background()
		for i := int64(0); i < 60; i++ {
			idx := curSlice - i
			key := ratelimit.TPMSlicePrefix(pid) + itoa(idx)
			if err := rds.SetexCtx(ctx, key, "10", 120); err != nil {
				t.Fatal(err)
			}
		}
		// One slice just outside the window (current - 60) must be cleaned and
		// not counted: sum = 60*10 = 600, plus reserve 10 → 610 <= 1000.
		outside := ratelimit.TPMSlicePrefix(pid) + itoa(curSlice-60)
		if err := rds.SetexCtx(ctx, outside, "500", 120); err != nil {
			t.Fatal(err)
		}
		if err := rds.SetexCtx(ctx, ratelimit.TPMTotalKey(pid), "600", 120); err != nil {
			t.Fatal(err)
		}
		res := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 10})
		if !res.Allowed {
			t.Fatalf("rejected: %s (expected sum 600 + 10)", res.Dimension)
		}
		if res.RemainingTokens != 390 {
			t.Errorf("RemainingTokens = %d, want 390 (1000 - 600 - 10)", res.RemainingTokens)
		}
		if v := redisGet(t, rds, outside); v != "" {
			t.Errorf("slice outside the window was not cleaned: %q", v)
		}
		if _, err := res.Lease.Release(ctx, ratelimit.ReleaseUsage{Tokens: 10}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("reserve uses input estimate plus min(max_completion_tokens, model default)", func(t *testing.T) {
		est := estimator.New()
		est.Register("test-", estimator.WordTokenizer{})
		input := []byte("one two three four") // 4 tokens
		if got := ratelimit.ReserveTokens(est, "test-model", input, 50, 200); got != 54 {
			t.Errorf("ReserveTokens(explicit 50) = %d, want 4+50=54", got)
		}
		if got := ratelimit.ReserveTokens(est, "test-model", input, 0, 200); got != 204 {
			t.Errorf("ReserveTokens(unspecified) = %d, want 4+200=204", got)
		}
		if got := ratelimit.ReserveTokens(est, "test-model", input, 999, 200); got != 204 {
			t.Errorf("ReserveTokens(capped) = %d, want 4+200=204", got)
		}
		// The reservation flows into the Lua decision.
		rds := sharedRDS(t)
		pid := newProjectID(t)
		cleanupProject(t, rds, pid)
		q := ratelimit.Quota{RPM: 10, TPM: 100, Concurrency: 5, MonthlyTokenQuota: 1000}
		l := ratelimit.New(rds, staticQuota(q), ratelimit.Config{})
		reserve := ratelimit.ReserveTokens(est, "claude-x", []byte("123456789"), 0, 30) // ceil(9/4)=3 + 30 = 33
		res := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: reserve})
		if !res.Allowed {
			t.Fatalf("rejected: %s", res.Dimension)
		}
		if n := redisInt(t, rds, ratelimit.TPMTotalKey(pid)); n != 33 {
			t.Errorf("tpm total = %d, want 33", n)
		}
		if _, err := res.Lease.Release(context.Background(), ratelimit.ReleaseUsage{Tokens: 10}); err != nil {
			t.Fatal(err)
		}
	})
}

func currentTPMSliceKey(t *testing.T, rds *redis.Redis, pid string) string {
	t.Helper()
	nowMs := redisNowMs(t, rds)
	return ratelimit.TPMSlicePrefix(pid) + itoa(nowMs/1000)
}

func TestTPM_ReleaseInLaterSliceClampsNegativeCounters(t *testing.T) {
	t.Parallel()
	rds := sharedRDS(t)
	pid := newProjectID(t)
	cleanupProject(t, rds, pid)
	ctx := context.Background()
	q := ratelimit.Quota{RPM: 100, TPM: 1000, Concurrency: 10, MonthlyTokenQuota: 100000}
	l := ratelimit.New(rds, staticQuota(q), ratelimit.Config{SliceDuration: 100 * time.Millisecond, Window: 2 * time.Second})
	res := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 100})
	if !res.Allowed {
		t.Fatalf("rejected: %s", res.Dimension)
	}
	// The reservation slice is cleared (as if it left the window) before the
	// release lands in a later slice with a negative delta.
	oldSlice := currentTPMSliceKey(t, rds, pid)
	if _, err := rds.DelCtx(ctx, oldSlice); err != nil {
		t.Fatal(err)
	}
	time.Sleep(120 * time.Millisecond)
	rel, err := res.Lease.Release(ctx, ratelimit.ReleaseUsage{Tokens: 40}) // delta -60 in a fresh slice
	if err != nil {
		t.Fatal(err)
	}
	if rel.Delta != -60 {
		t.Errorf("Delta = %d, want -60", rel.Delta)
	}
	if rel.SliceTokens < 0 || rel.TotalTokens < 0 {
		t.Errorf("negative counters after release: slice=%d total=%d", rel.SliceTokens, rel.TotalTokens)
	}
	if got := redisInt(t, rds, ratelimit.TPMTotalKey(pid)); got < 0 {
		t.Errorf("tpm total = %d, must not be negative", got)
	}
	// A subsequent acquire still sees a consistent remaining budget.
	next := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 100})
	if !next.Allowed {
		t.Fatalf("next rejected: %s", next.Dimension)
	}
	if _, err := next.Lease.Release(ctx, ratelimit.ReleaseUsage{Tokens: 100}); err != nil {
		t.Fatal(err)
	}
}
