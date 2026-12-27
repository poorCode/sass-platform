package ratelimit_test

import (
	"context"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
)

// T-QL-02: concurrency leases — INCR over limit rolls back and rejects with
// concurrency_limit_exceeded + Retry-After; lease TTL 120s; heartbeat renews;
// release DECR + deletes the lease; a crashed process's lease is released
// naturally by the lease TTL.
func TestConcurrency_LeaseTTLHeartbeatReleaseAndCrashExpiry(t *testing.T) {
	t.Parallel()

	t.Run("default lease TTL is 120s and lease key carries it", func(t *testing.T) {
		rds := sharedRDS(t)
		pid := newProjectID(t)
		cleanupProject(t, rds, pid)
		l := ratelimit.New(rds, staticQuota(ratelimit.Quota{RPM: 10, TPM: 1000, Concurrency: 2, MonthlyTokenQuota: 1000}), ratelimit.Config{})
		req := newRequestID(t)
		res := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: req, ReserveTokens: 10})
		if !res.Allowed {
			t.Fatalf("rejected: %s", res.Dimension)
		}
		ttl := redisPttlMs(t, rds, ratelimit.LeaseKey(pid, req))
		if ttl <= 0 || ttl > int64((120*time.Second).Milliseconds()) || ttl < int64((119*time.Second).Milliseconds()) {
			t.Fatalf("lease PTTL = %dms, want ~120s", ttl)
		}
		if _, err := res.Lease.Release(context.Background(), ratelimit.ReleaseUsage{Tokens: 10}); err != nil {
			t.Fatal(err)
		}
		if v := redisGet(t, rds, ratelimit.LeaseKey(pid, req)); v != "" {
			t.Errorf("lease key still exists after Release: %q", v)
		}
		if n := redisInt(t, rds, ratelimit.ConcurrencyKey(pid)); n != 0 {
			t.Errorf("concurrency counter = %d after Release, want 0", n)
		}
	})

	t.Run("over limit rejects with Retry-After and keeps counter rolled back", func(t *testing.T) {
		rds := sharedRDS(t)
		pid := newProjectID(t)
		cleanupProject(t, rds, pid)
		q := ratelimit.Quota{RPM: 100, TPM: 100000, Concurrency: 2, MonthlyTokenQuota: 100000}
		l := ratelimit.New(rds, staticQuota(q), ratelimit.Config{LeaseTTL: 5 * time.Second})
		var leases []*ratelimit.Lease
		for i := 0; i < 2; i++ {
			res := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 10})
			if !res.Allowed {
				t.Fatalf("acquire %d rejected: %s", i, res.Dimension)
			}
			leases = append(leases, res.Lease)
		}
		third := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 10})
		if third.Allowed || third.Dimension != ratelimit.DimensionConcurrency {
			t.Fatalf("third = allowed=%v dim=%s, want rejected concurrency", third.Allowed, third.Dimension)
		}
		if third.RetryAfterMs <= 0 || third.RetryAfterMs > int64((5*time.Second).Milliseconds()) {
			t.Errorf("RetryAfterMs = %d, want in (0, 5000]", third.RetryAfterMs)
		}
		h := third.Headers()
		if h["Retry-After"] == "" || h["Retry-After"] == "0" {
			t.Errorf("Retry-After = %q, want >= 1", h["Retry-After"])
		}
		if h["x-should-retry"] != "true" {
			t.Errorf("x-should-retry = %q, want true", h["x-should-retry"])
		}
		if third.Lease != nil {
			t.Error("rejected result carries a lease")
		}
		if n := redisInt(t, rds, ratelimit.ConcurrencyKey(pid)); n != 2 {
			t.Errorf("counter = %d after rejected INCR, want 2 (rolled back)", n)
		}
		// The rejected request must not have left a lease key behind.
		if n := redisZCard(t, rds, ratelimit.ConcurrencyExpiryKey(pid)); n != 2 {
			t.Errorf("expiry index size = %d, want 2", n)
		}
		// Release both leases; a new acquire then succeeds.
		for _, le := range leases {
			if _, err := le.Release(context.Background(), ratelimit.ReleaseUsage{Tokens: 10}); err != nil {
				t.Fatal(err)
			}
		}
		if n := redisInt(t, rds, ratelimit.ConcurrencyKey(pid)); n != 0 {
			t.Errorf("counter = %d after releases, want 0", n)
		}
		next := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 10})
		if !next.Allowed {
			t.Fatalf("acquire after release rejected: %s", next.Dimension)
		}
		if _, err := next.Lease.Release(context.Background(), ratelimit.ReleaseUsage{Tokens: 10}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("heartbeat renews the lease past its original TTL", func(t *testing.T) {
		rds := sharedRDS(t)
		pid := newProjectID(t)
		cleanupProject(t, rds, pid)
		q := ratelimit.Quota{RPM: 100, TPM: 100000, Concurrency: 1, MonthlyTokenQuota: 100000}
		leaseTTL := 400 * time.Millisecond
		l := ratelimit.New(rds, staticQuota(q), ratelimit.Config{LeaseTTL: leaseTTL, HeartbeatInterval: 120 * time.Millisecond})
		req := newRequestID(t)
		res := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: req, ReserveTokens: 10})
		if !res.Allowed {
			t.Fatalf("rejected: %s", res.Dimension)
		}
		// Sleep past the original lease TTL in two heartbeat-sized steps,
		// renewing in between.
		for i := 0; i < 3; i++ {
			time.Sleep(leaseTTL / 2)
			ok, err := res.Lease.Heartbeat(context.Background())
			if err != nil || !ok {
				t.Fatalf("heartbeat %d: ok=%v err=%v", i, ok, err)
			}
		}
		// The lease is still held after > leaseTTL elapsed.
		second := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 10})
		if second.Allowed || second.Dimension != ratelimit.DimensionConcurrency {
			t.Fatalf("second = allowed=%v dim=%s, want concurrency (lease should still be held)", second.Allowed, second.Dimension)
		}
		if n := redisInt(t, rds, ratelimit.ConcurrencyKey(pid)); n != 1 {
			t.Errorf("counter = %d, want 1", n)
		}
		if _, err := res.Lease.Release(context.Background(), ratelimit.ReleaseUsage{Tokens: 10}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("RunHeartbeat keeps a lease alive until cancelled", func(t *testing.T) {
		rds := sharedRDS(t)
		pid := newProjectID(t)
		cleanupProject(t, rds, pid)
		q := ratelimit.Quota{RPM: 100, TPM: 100000, Concurrency: 1, MonthlyTokenQuota: 100000}
		leaseTTL := 300 * time.Millisecond
		l := ratelimit.New(rds, staticQuota(q), ratelimit.Config{LeaseTTL: leaseTTL, HeartbeatInterval: 80 * time.Millisecond})
		res := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 10})
		if !res.Allowed {
			t.Fatalf("rejected: %s", res.Dimension)
		}
		if got := res.Lease.HeartbeatInterval(); got != 80*time.Millisecond {
			t.Fatalf("HeartbeatInterval() = %v, want 80ms", got)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			res.Lease.RunHeartbeat(ctx)
		}()
		time.Sleep(leaseTTL * 2)
		// Still held because the goroutine renewed it.
		if n := redisInt(t, rds, ratelimit.ConcurrencyKey(pid)); n != 1 {
			t.Errorf("counter = %d while heartbeating, want 1", n)
		}
		cancel()
		<-done
		if _, err := res.Lease.Release(context.Background(), ratelimit.ReleaseUsage{Tokens: 10}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("crash: lease expires by TTL and counter heals", func(t *testing.T) {
		rds := sharedRDS(t)
		pid := newProjectID(t)
		cleanupProject(t, rds, pid)
		q := ratelimit.Quota{RPM: 100, TPM: 100000, Concurrency: 1, MonthlyTokenQuota: 100000}
		leaseTTL := 250 * time.Millisecond
		l := ratelimit.New(rds, staticQuota(q), ratelimit.Config{LeaseTTL: leaseTTL})
		// Simulate a crashed process: acquire and never release, without
		// heartbeats.
		crashed := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 10})
		if !crashed.Allowed {
			t.Fatalf("rejected: %s", crashed.Dimension)
		}
		// While the lease is alive, the limit holds.
		blocked := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 10})
		if blocked.Allowed || blocked.Dimension != ratelimit.DimensionConcurrency {
			t.Fatalf("blocked = allowed=%v dim=%s, want concurrency", blocked.Allowed, blocked.Dimension)
		}
		// After the lease TTL (Redis TIME), the lease is gone and the slot is
		// usable again even though the crashed process never released.
		var recovered *ratelimit.Result
		ok := waitFor(t, 2*time.Second, func() bool {
			r := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 10})
			if r.Allowed {
				recovered = r
				return true
			}
			return false
		})
		if !ok {
			t.Fatal("concurrency slot was not recovered after lease TTL")
		}
		if n := redisInt(t, rds, ratelimit.ConcurrencyKey(pid)); n != 1 {
			t.Errorf("counter = %d after recovery, want 1 (healed to live leases)", n)
		}
		if _, err := recovered.Lease.Release(context.Background(), ratelimit.ReleaseUsage{Tokens: 10}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("lost lease: heartbeat reports false and release does not decrement others", func(t *testing.T) {
		rds := sharedRDS(t)
		pid := newProjectID(t)
		cleanupProject(t, rds, pid)
		q := ratelimit.Quota{RPM: 100, TPM: 100000, Concurrency: 2, MonthlyTokenQuota: 100000}
		l := ratelimit.New(rds, staticQuota(q), ratelimit.Config{LeaseTTL: 250 * time.Millisecond})
		r1 := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 10})
		if !r1.Allowed {
			t.Fatal("setup acquire r1 failed")
		}
		// Acquire r2 partway through r1's lease and keep r2 renewed, so r1
		// expires while r2 is still alive.
		time.Sleep(150 * time.Millisecond)
		r2 := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 10})
		if !r2.Allowed {
			t.Fatal("setup acquire r2 failed")
		}
		time.Sleep(180 * time.Millisecond)
		if _, err := r2.Lease.Heartbeat(context.Background()); err != nil {
			t.Fatal(err)
		}
		ok, err := r1.Lease.Heartbeat(context.Background())
		if err != nil || ok {
			t.Fatalf("heartbeat after expiry: ok=%v err=%v, want false", ok, err)
		}
		// Releasing the expired r1 must not drop r2's slot: healed counter is 1.
		if _, err := r1.Lease.Release(context.Background(), ratelimit.ReleaseUsage{Tokens: 10}); err != nil {
			t.Fatal(err)
		}
		if n := redisInt(t, rds, ratelimit.ConcurrencyKey(pid)); n != 1 {
			t.Errorf("counter = %d after expired lease release, want 1", n)
		}
		// Double release is rejected.
		if _, err := r1.Lease.Release(context.Background(), ratelimit.ReleaseUsage{Tokens: 10}); !errorsIs(err, ratelimit.ErrLeaseReleased) {
			t.Errorf("second Release err = %v, want ErrLeaseReleased", err)
		}
		if _, err := r2.Lease.Release(context.Background(), ratelimit.ReleaseUsage{Tokens: 10}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("invalid input is rejected", func(t *testing.T) {
		rds := sharedRDS(t)
		l := ratelimit.New(rds, nil, ratelimit.Config{})
		if _, err := l.Acquire(context.Background(), ratelimit.AcquireInput{RequestID: "req_x"}); !errorsIs(err, ratelimit.ErrInvalidInput) {
			t.Errorf("missing project err = %v, want ErrInvalidInput", err)
		}
		if _, err := l.Acquire(context.Background(), ratelimit.AcquireInput{ProjectID: "prj_x"}); !errorsIs(err, ratelimit.ErrInvalidInput) {
			t.Errorf("missing request err = %v, want ErrInvalidInput", err)
		}
	})
}
