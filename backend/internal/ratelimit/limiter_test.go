package ratelimit_test

import (
	"context"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
)

// ---------------------------------------------------------------------------
// T-QL-01: decision order concurrency → RPM → TPM → monthly quota; the first
// exceeded dimension rejects immediately and later dimensions are not checked.
// ---------------------------------------------------------------------------

func TestAcquire_DecisionOrderAndShortCircuit(t *testing.T) {
	t.Parallel()
	rds := sharedRDS(t)
	pid := newProjectID(t)
	cleanupProject(t, rds, pid)

	// RPM is exhausted while TPM and monthly quota have ample room: the request
	// must fail with RPM (not a later dimension) and consume no TPM/monthly.
	t.Run("rpm exhausted rejects before tpm and monthly", func(t *testing.T) {
		pid := newProjectID(t)
		cleanupProject(t, rds, pid)
		q := ratelimit.Quota{RPM: 2, TPM: 1000, Concurrency: 5, MonthlyTokenQuota: 10000}
		l := ratelimit.New(rds, staticQuota(q), ratelimit.Config{})
		ctx := context.Background()

		var leases []*ratelimit.Lease
		for i := 0; i < 2; i++ {
			r := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 10})
			if !r.Allowed {
				t.Fatalf("request %d rejected: %s", i, r.Dimension)
			}
			leases = append(leases, r.Lease)
		}
		third := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 10})
		if third.Allowed || third.Dimension != ratelimit.DimensionRPM {
			t.Fatalf("third = allowed=%v dim=%s, want rejected rpm", third.Allowed, third.Dimension)
		}
		if n := mustParseInt(t, redisGet(t, rds, ratelimit.TPMTotalKey(pid))); n != 20 {
			t.Errorf("TPM total = %d, want 20 (rejected request must not reserve TPM)", n)
		}
		if n := mustParseInt(t, redisGet(t, rds, ratelimit.MonthlyQuotaKey(pid, time.Now()))); n != 20 {
			t.Errorf("monthly = %d, want 20 (rejected request must not reserve monthly)", n)
		}
		// Concurrency was acquired and released for the rejected request; only
		// the two live leases remain.
		if n := redisInt(t, rds, ratelimit.ConcurrencyKey(pid)); n != 2 {
			t.Errorf("concurrency = %d, want 2", n)
		}
		for _, le := range leases {
			if _, err := le.Release(ctx, ratelimit.ReleaseUsage{Tokens: 5}); err != nil {
				t.Fatal(err)
			}
		}
	})

	// TPM exhausted rejects with rate_limit_exceeded and leaves RPM/concurrency
	// rolled back.
	t.Run("tpm exhausted rejects before monthly", func(t *testing.T) {
		pid := newProjectID(t)
		cleanupProject(t, rds, pid)
		q := ratelimit.Quota{RPM: 10, TPM: 100, Concurrency: 5, MonthlyTokenQuota: 100000}
		l := ratelimit.New(rds, staticQuota(q), ratelimit.Config{})
		req := newRequestID(t)
		res := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: req, ReserveTokens: 80})
		if !res.Allowed {
			t.Fatalf("first rejected: %s", res.Dimension)
		}
		second := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 30})
		if second.Allowed || second.Dimension != ratelimit.DimensionTPM {
			t.Fatalf("second = allowed=%v dim=%s, want rejected tpm", second.Allowed, second.Dimension)
		}
		if n := redisZCard(t, rds, ratelimit.RPMKey(pid)); n != 1 {
			t.Errorf("RPM members = %d, want 1", n)
		}
		if n := redisInt(t, rds, ratelimit.ConcurrencyKey(pid)); n != 1 {
			t.Errorf("concurrency = %d, want 1", n)
		}
		if n := mustParseInt(t, redisGet(t, rds, ratelimit.MonthlyQuotaKey(pid, time.Now()))); n != 80 {
			t.Errorf("monthly = %d, want 80", n)
		}
		if _, err := res.Lease.Release(context.Background(), ratelimit.ReleaseUsage{Tokens: 80}); err != nil {
			t.Fatal(err)
		}
	})

	// Concurrency exhausted rejects first (before RPM etc.); Retry-After comes
	// from the nearest lease expiry.
	t.Run("concurrency exhausted rejects first", func(t *testing.T) {
		pid := newProjectID(t)
		cleanupProject(t, rds, pid)
		q := ratelimit.Quota{RPM: 10, TPM: 1000, Concurrency: 1, MonthlyTokenQuota: 1000}
		l := ratelimit.New(rds, staticQuota(q), ratelimit.Config{})
		res := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 5})
		if !res.Allowed {
			t.Fatalf("first rejected: %s", res.Dimension)
		}
		second := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 1000})
		if second.Allowed || second.Dimension != ratelimit.DimensionConcurrency {
			t.Fatalf("second = allowed=%v dim=%s, want concurrency", second.Allowed, second.Dimension)
		}
		if second.RetryAfterMs < 1 {
			t.Fatalf("concurrency RetryAfterMs = %d, want >= 1", second.RetryAfterMs)
		}
		if _, err := res.Lease.Release(context.Background(), ratelimit.ReleaseUsage{Tokens: 5}); err != nil {
			t.Fatal(err)
		}
	})

	// Monthly quota exhausted rejects with quota_exceeded and no Retry-After.
	t.Run("monthly quota exhausted rejects last", func(t *testing.T) {
		pid := newProjectID(t)
		cleanupProject(t, rds, pid)
		q := ratelimit.Quota{RPM: 10, TPM: 1000, Concurrency: 5, MonthlyTokenQuota: 50}
		l := ratelimit.New(rds, staticQuota(q), ratelimit.Config{})
		first := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 40})
		if !first.Allowed {
			t.Fatalf("first rejected: %s", first.Dimension)
		}
		second := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 11})
		if second.Allowed || second.Dimension != ratelimit.DimensionMonthlyQuota {
			t.Fatalf("second = allowed=%v dim=%s, want monthly_quota", second.Allowed, second.Dimension)
		}
		if second.RetryAfterMs != 0 {
			t.Errorf("quota RetryAfterMs = %d, want 0", second.RetryAfterMs)
		}
		if n := redisZCard(t, rds, ratelimit.RPMKey(pid)); n != 1 {
			t.Errorf("RPM members = %d, want 1 (monthly rejection rolls back RPM)", n)
		}
		if n := mustParseInt(t, redisGet(t, rds, ratelimit.TPMTotalKey(pid))); n != 40 {
			t.Errorf("TPM total = %d, want 40 (rolled back)", n)
		}
		if _, err := first.Lease.Release(context.Background(), ratelimit.ReleaseUsage{Tokens: 40}); err != nil {
			t.Fatal(err)
		}
	})
}
