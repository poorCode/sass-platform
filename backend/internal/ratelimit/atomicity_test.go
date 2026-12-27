package ratelimit_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
)

// T-QL-06: single-Lua atomicity — many goroutines against the same project
// never overshoot the RPM, TPM, concurrency or monthly limits; clocks come
// from Redis TIME.
func TestAtomicity_ConcurrentGoroutinesNeverOvershoot(t *testing.T) {
	t.Parallel()

	t.Run("RPM: exactly limit allowed under concurrent acquires", func(t *testing.T) {
		rds := sharedRDS(t)
		pid := newProjectID(t)
		cleanupProject(t, rds, pid)
		const limit = 25
		const workers = 120
		q := ratelimit.Quota{RPM: limit, TPM: 10000000, Concurrency: 1000, MonthlyTokenQuota: 100000000}
		l := ratelimit.New(rds, staticQuota(q), ratelimit.Config{})
		var allowed, rejected atomic.Int64
		var wg sync.WaitGroup
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				res, err := l.Acquire(context.Background(), ratelimit.AcquireInput{
					ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 1,
				})
				if err != nil {
					t.Errorf("Acquire: %v", err)
					return
				}
				if res.Allowed {
					allowed.Add(1)
					if _, err := res.Lease.Release(context.Background(), ratelimit.ReleaseUsage{Tokens: 1}); err != nil {
						t.Errorf("Release: %v", err)
					}
				} else {
					rejected.Add(1)
				}
			}()
		}
		wg.Wait()
		if allowed.Load() != limit {
			t.Errorf("allowed = %d, want exactly %d (workers %d)", allowed.Load(), limit, workers)
		}
		if rejected.Load() != workers-limit {
			t.Errorf("rejected = %d, want %d", rejected.Load(), workers-limit)
		}
		if n := redisZCard(t, rds, ratelimit.RPMKey(pid)); n != limit {
			t.Errorf("RPM ZSET size = %d, want %d", n, limit)
		}
	})

	t.Run("concurrency: never more than limit leases held", func(t *testing.T) {
		rds := sharedRDS(t)
		pid := newProjectID(t)
		cleanupProject(t, rds, pid)
		const limit = 8
		const workers = 60
		q := ratelimit.Quota{RPM: 100000, TPM: 100000000, Concurrency: limit, MonthlyTokenQuota: 100000000}
		l := ratelimit.New(rds, staticQuota(q), ratelimit.Config{})
		var held, maxHeld, allowed atomic.Int64
		var mu sync.Mutex
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				res, err := l.Acquire(context.Background(), ratelimit.AcquireInput{
					ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 1,
				})
				if err != nil {
					t.Errorf("Acquire: %v", err)
					return
				}
				if !res.Allowed {
					return
				}
				allowed.Add(1)
				cur := held.Add(1)
				mu.Lock()
				if cur > maxHeld.Load() {
					maxHeld.Store(cur)
				}
				mu.Unlock()
				time.Sleep(5 * time.Millisecond)
				held.Add(-1)
				if _, err := res.Lease.Release(context.Background(), ratelimit.ReleaseUsage{Tokens: 1}); err != nil {
					t.Errorf("Release: %v", err)
				}
			}()
		}
		close(start)
		wg.Wait()
		if maxHeld.Load() > limit {
			t.Errorf("max concurrent leases = %d, want <= %d", maxHeld.Load(), limit)
		}
		if allowed.Load() == 0 {
			t.Error("no request was allowed")
		}
		if n := redisInt(t, rds, ratelimit.ConcurrencyKey(pid)); n != 0 {
			t.Errorf("concurrency counter after all releases = %d, want 0", n)
		}
	})

	t.Run("TPM: total reserved never exceeds the limit", func(t *testing.T) {
		rds := sharedRDS(t)
		pid := newProjectID(t)
		cleanupProject(t, rds, pid)
		const limit = 100
		const workers = 60
		const reserve = 10
		q := ratelimit.Quota{RPM: 100000, TPM: limit, Concurrency: 1000, MonthlyTokenQuota: 1000000}
		l := ratelimit.New(rds, staticQuota(q), ratelimit.Config{})
		var allowed atomic.Int64
		var wg sync.WaitGroup
		var leasesMu sync.Mutex
		var leases []*ratelimit.Lease
		start := make(chan struct{})
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				res, err := l.Acquire(context.Background(), ratelimit.AcquireInput{
					ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: reserve,
				})
				if err != nil {
					t.Errorf("Acquire: %v", err)
					return
				}
				if !res.Allowed {
					if res.Dimension != ratelimit.DimensionTPM {
						t.Errorf("unexpected rejection dimension %s", res.Dimension)
					}
					return
				}
				allowed.Add(1)
				leasesMu.Lock()
				leases = append(leases, res.Lease)
				leasesMu.Unlock()
			}()
		}
		close(start)
		wg.Wait()
		if allowed.Load() != limit/reserve {
			t.Errorf("allowed = %d, want %d", allowed.Load(), limit/reserve)
		}
		if n := redisInt(t, rds, ratelimit.TPMTotalKey(pid)); n != limit {
			t.Errorf("TPM total = %d, want %d", n, limit)
		}
		for _, le := range leases {
			if _, err := le.Release(context.Background(), ratelimit.ReleaseUsage{Tokens: reserve}); err != nil {
				t.Fatal(err)
			}
		}
	})

	t.Run("monthly quota: total reserved never exceeds the quota", func(t *testing.T) {
		rds := sharedRDS(t)
		pid := newProjectID(t)
		cleanupProject(t, rds, pid)
		const quota = 250
		const workers = 80
		const reserve = 25
		q := ratelimit.Quota{RPM: 100000, TPM: 100000, Concurrency: 1000, MonthlyTokenQuota: quota}
		l := ratelimit.New(rds, staticQuota(q), ratelimit.Config{})
		var allowed atomic.Int64
		var wg sync.WaitGroup
		var leasesMu sync.Mutex
		var leases []*ratelimit.Lease
		start := make(chan struct{})
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				res, err := l.Acquire(context.Background(), ratelimit.AcquireInput{
					ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: reserve,
				})
				if err != nil {
					t.Errorf("Acquire: %v", err)
					return
				}
				if !res.Allowed {
					if res.Dimension != ratelimit.DimensionMonthlyQuota {
						t.Errorf("unexpected rejection dimension %s", res.Dimension)
					}
					return
				}
				allowed.Add(1)
				leasesMu.Lock()
				leases = append(leases, res.Lease)
				leasesMu.Unlock()
			}()
		}
		close(start)
		wg.Wait()
		if allowed.Load() != quota/reserve {
			t.Errorf("allowed = %d, want %d", allowed.Load(), quota/reserve)
		}
		key := ratelimit.MonthlyQuotaKey(pid, time.Now())
		if n := redisInt(t, rds, key); n != quota {
			t.Errorf("monthly used = %d, want %d", n, quota)
		}
		for _, le := range leases {
			if _, err := le.Release(context.Background(), ratelimit.ReleaseUsage{Tokens: reserve}); err != nil {
				t.Fatal(err)
			}
		}
	})

	t.Run("mixed dimensions: concurrent acquires with reconcile keep monthly == sum of actuals", func(t *testing.T) {
		rds := sharedRDS(t)
		pid := newProjectID(t)
		cleanupProject(t, rds, pid)
		q := ratelimit.Quota{RPM: 100000, TPM: 100000, Concurrency: 1000, MonthlyTokenQuota: 100000}
		l := ratelimit.New(rds, staticQuota(q), ratelimit.Config{})
		const workers = 40
		var wg sync.WaitGroup
		var actualSum atomic.Int64
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				reserve := 50 + i
				actual := 20 + i
				res, err := l.Acquire(context.Background(), ratelimit.AcquireInput{
					ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: reserve,
				})
				if err != nil {
					t.Errorf("Acquire: %v", err)
					return
				}
				if !res.Allowed {
					t.Errorf("unexpected rejection: %s", res.Dimension)
					return
				}
				rel, err := res.Lease.Release(context.Background(), ratelimit.ReleaseUsage{Tokens: actual})
				if err != nil {
					t.Errorf("Release: %v", err)
					return
				}
				if rel.Delta != int64(actual-reserve) {
					t.Errorf("delta = %d, want %d", rel.Delta, actual-reserve)
				}
				actualSum.Add(int64(actual))
			}(i)
		}
		wg.Wait()
		got := redisInt(t, rds, ratelimit.MonthlyQuotaKey(pid, time.Now()))
		if got != actualSum.Load() {
			t.Errorf("monthly = %d, want sum of actuals = %d", got, actualSum.Load())
		}
		if got := redisInt(t, rds, ratelimit.TPMTotalKey(pid)); got != actualSum.Load() {
			t.Errorf("tpm total = %d, want sum of actuals = %d", got, actualSum.Load())
		}
		if n := redisInt(t, rds, ratelimit.ConcurrencyKey(pid)); n != 0 {
			t.Errorf("concurrency = %d, want 0", n)
		}
	})
}
