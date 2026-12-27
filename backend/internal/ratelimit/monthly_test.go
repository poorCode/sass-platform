package ratelimit_test

import (
	"context"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
)

// T-QL-05: monthly quota key quota:month:<project_id>:<yyyymm> (UTC natural
// month), TTL to end of month + 7 days, reserve on entry, reconcile delta at
// release, quota_exceeded is 429 with NO Retry-After and x-should-retry: false.
func TestMonthlyQuota_KeyTTLReserveReconcileAndError(t *testing.T) {
	t.Parallel()

	t.Run("key naming, UTC month bounds and TTL to end of month plus 7 days", func(t *testing.T) {
		// Pure calendar checks.
		ts := time.Date(2026, 12, 15, 10, 30, 0, 0, time.UTC)
		if got := ratelimit.MonthlyQuotaKey("prj_x", ts); got != "quota:month:prj_x:202612" {
			t.Errorf("MonthlyQuotaKey = %q", got)
		}
		start, end := ratelimit.MonthBounds(ts)
		if !start.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) {
			t.Errorf("start = %v", start)
		}
		if !end.Equal(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)) {
			t.Errorf("end = %v", end)
		}
		if got := ratelimit.QuotaMonthExpiry(ts); !got.Equal(time.Date(2027, 1, 8, 0, 0, 0, 0, time.UTC)) {
			t.Errorf("QuotaMonthExpiry = %v, want 2027-01-08T00:00:00Z", got)
		}
		// A non-UTC input still maps to the UTC month.
		loc := time.FixedZone("UTC+8", 8*3600)
		// 2027-01-01 03:00 UTC+8 is 2026-12-31 19:00 UTC → December 2026.
		if got := ratelimit.MonthlyQuotaKey("prj_x", time.Date(2027, 1, 1, 3, 0, 0, 0, loc)); got != "quota:month:prj_x:202612" {
			t.Errorf("MonthlyQuotaKey(non-UTC) = %q, want 202612", got)
		}

		// Redis key + TTL under real Redis TIME.
		rds := sharedRDS(t)
		pid := newProjectID(t)
		cleanupProject(t, rds, pid)
		l := ratelimit.New(rds, staticQuota(ratelimit.Quota{RPM: 10, TPM: 1000, Concurrency: 5, MonthlyTokenQuota: 1000}), ratelimit.Config{})
		now := time.UnixMilli(redisNowMs(t, rds)).UTC()
		key := ratelimit.MonthlyQuotaKey(pid, now)
		res := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 250})
		if !res.Allowed {
			t.Fatalf("rejected: %s", res.Dimension)
		}
		if got := redisInt(t, rds, key); got != 250 {
			t.Errorf("%s = %d, want 250", key, got)
		}
		expiry := ratelimit.QuotaMonthExpiry(now)
		wantTTL := int64(time.Until(expiry).Milliseconds())
		// Allow a generous 2s tolerance for test execution time.
		if ttl := redisPttlMs(t, rds, key); ttl < wantTTL-2000 || ttl > wantTTL+2000 {
			t.Errorf("monthly key PTTL = %dms, want ~%dms (to %s)", ttl, wantTTL, expiry.Format(time.RFC3339))
		}
		if _, err := res.Lease.Release(context.Background(), ratelimit.ReleaseUsage{Tokens: 100}); err != nil {
			t.Fatal(err)
		}
		if got := redisInt(t, rds, key); got != 100 {
			t.Errorf("monthly after reconcile = %d, want 100", got)
		}
	})

	t.Run("UTC natural month reset: previous month key is not counted", func(t *testing.T) {
		rds := sharedRDS(t)
		pid := newProjectID(t)
		cleanupProject(t, rds, pid)
		now := time.UnixMilli(redisNowMs(t, rds)).UTC()
		prevMonth := now.AddDate(0, -1, 0)
		prevKey := ratelimit.MonthlyQuotaKey(pid, prevMonth)
		curKey := ratelimit.MonthlyQuotaKey(pid, now)
		if prevKey == curKey {
			t.Fatalf("prev and current month keys are equal: %s", curKey)
		}
		// Previous month is maxed out; the current month starts at zero.
		ctx := context.Background()
		if err := rds.SetexCtx(ctx, prevKey, "1000", 3600); err != nil {
			t.Fatal(err)
		}
		l := ratelimit.New(rds, staticQuota(ratelimit.Quota{RPM: 10, TPM: 1000, Concurrency: 5, MonthlyTokenQuota: 1000}), ratelimit.Config{})
		res := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 400})
		if !res.Allowed {
			t.Fatalf("rejected in new month: %s (previous month must not count)", res.Dimension)
		}
		if got := redisInt(t, rds, curKey); got != 400 {
			t.Errorf("current month = %d, want 400", got)
		}
		if got := redisInt(t, rds, prevKey); got != 1000 {
			t.Errorf("previous month key changed: %d, want 1000", got)
		}
		if _, err := res.Lease.Release(ctx, ratelimit.ReleaseUsage{Tokens: 400}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("quota_exceeded: 429, no Retry-After, x-should-retry false, message names dimension and limit", func(t *testing.T) {
		rds := sharedRDS(t)
		pid := newProjectID(t)
		cleanupProject(t, rds, pid)
		q := ratelimit.Quota{RPM: 10, TPM: 10000, Concurrency: 5, MonthlyTokenQuota: 500}
		l := ratelimit.New(rds, staticQuota(q), ratelimit.Config{})
		ctx := context.Background()
		first := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 450})
		if !first.Allowed {
			t.Fatalf("first rejected: %s", first.Dimension)
		}
		second := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 51})
		if second.Allowed || second.Dimension != ratelimit.DimensionMonthlyQuota {
			t.Fatalf("second = allowed=%v dim=%s, want monthly_quota", second.Allowed, second.Dimension)
		}
		if second.RetryAfterMs != 0 {
			t.Errorf("RetryAfterMs = %d, want 0", second.RetryAfterMs)
		}
		h := second.Headers()
		if _, ok := h["Retry-After"]; ok {
			t.Errorf("quota_exceeded must not carry Retry-After: %v", h)
		}
		if _, ok := h["retry-after-ms"]; ok {
			t.Errorf("quota_exceeded must not carry retry-after-ms: %v", h)
		}
		if h["x-should-retry"] != "false" {
			t.Errorf("x-should-retry = %q, want false", h["x-should-retry"])
		}
		// Both x-ratelimit-* groups are present (T-QL-07).
		for _, k := range []string{
			"x-ratelimit-limit-requests", "x-ratelimit-remaining-requests", "x-ratelimit-reset-requests",
			"x-ratelimit-limit-tokens", "x-ratelimit-remaining-tokens", "x-ratelimit-reset-tokens",
		} {
			if _, ok := h[k]; !ok {
				t.Errorf("missing header %q in %v", k, h)
			}
		}
		if h["x-ratelimit-limit-tokens"] != "10000" || h["x-ratelimit-limit-requests"] != "10" {
			t.Errorf("limit headers = %v", h)
		}

		e := second.Error()
		if e == nil {
			t.Fatal("Error() = nil for rejected result")
		}
		if e.Status != 429 || e.Code != "quota_exceeded" || e.Type != "rate_limit_error" {
			t.Errorf("error = status %d code %q type %q", e.Status, e.Code, e.Type)
		}
		if e.Param != nil {
			t.Errorf("param = %v, want nil (JSON null)", *e.Param)
		}
		if !contains(e.Message, "Monthly token quota") || !contains(e.Message, "500") {
			t.Errorf("message = %q, want quota dimension and limit", e.Message)
		}
		if e.RetryAfter != 0 {
			t.Errorf("error RetryAfter = %d, want 0", e.RetryAfter)
		}
		if e.Headers["x-should-retry"] != "false" {
			t.Errorf("error headers = %v", e.Headers)
		}
		if _, ok := e.Headers["Retry-After"]; ok {
			t.Errorf("error headers carry Retry-After: %v", e.Headers)
		}
		// Rejected request reserved nothing.
		if got := redisInt(t, rds, ratelimit.MonthlyQuotaKey(pid, time.Now())); got != 450 {
			t.Errorf("monthly = %d, want 450", got)
		}
		if got := redisInt(t, rds, ratelimit.TPMTotalKey(pid)); got != 450 {
			t.Errorf("tpm total = %d, want 450", got)
		}
		// Releasing the first request reconciles monthly (450 reserved → 100 actual).
		rel, err := first.Lease.Release(ctx, ratelimit.ReleaseUsage{Tokens: 100})
		if err != nil {
			t.Fatal(err)
		}
		if rel.MonthlyTokens != 100 {
			t.Errorf("MonthlyTokens = %d, want 100", rel.MonthlyTokens)
		}
		// Now a 400-token request fits (100 + 400 <= 500).
		third := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 400})
		if !third.Allowed {
			t.Fatalf("third rejected after reconcile: %s", third.Dimension)
		}
		if _, err := third.Lease.Release(ctx, ratelimit.ReleaseUsage{Tokens: 400}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("release delta never drives monthly counter negative", func(t *testing.T) {
		rds := sharedRDS(t)
		pid := newProjectID(t)
		cleanupProject(t, rds, pid)
		l := ratelimit.New(rds, staticQuota(ratelimit.Quota{RPM: 10, TPM: 1000, Concurrency: 5, MonthlyTokenQuota: 1000}), ratelimit.Config{})
		ctx := context.Background()
		res := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 10})
		if !res.Allowed {
			t.Fatal("rejected")
		}
		// Simulate the daily reconciliation having already zeroed the counter.
		key := ratelimit.MonthlyQuotaKey(pid, time.Now())
		if _, err := rds.DoCtx(ctx, "SET", key, "0"); err != nil {
			t.Fatal(err)
		}
		rel, err := res.Lease.Release(ctx, ratelimit.ReleaseUsage{Tokens: 100}) // delta +90
		if err != nil {
			t.Fatal(err)
		}
		if rel.MonthlyTokens != 90 {
			t.Errorf("MonthlyTokens = %d, want 90", rel.MonthlyTokens)
		}
	})
}
