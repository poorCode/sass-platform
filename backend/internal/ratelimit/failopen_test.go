package ratelimit_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
)

// docs/operations/testing-strategy.md §2.4 / ADR-0007: when the limiter Redis
// is unavailable the decision fails open — the request is allowed, a
// metric/alert event is emitted and a warning is logged, distinguished from
// auth fail-closed. Only a PG quota-source failure surfaces as an error.
func TestFailOpen_RedisUnavailableAllowsAndEmitsEvent(t *testing.T) {
	t.Parallel()

	t.Run("acquire fails open with FailOpen=true, observer event, counter and lease", func(t *testing.T) {
		rds := closedRedis(t)
		var mu sync.Mutex
		var events []ratelimit.Event
		l := ratelimit.New(rds, staticQuota(ratelimit.Quota{RPM: 1, TPM: 100, Concurrency: 1, MonthlyTokenQuota: 100}), ratelimit.Config{},
			ratelimit.WithObserver(ratelimit.ObserverFunc(func(e ratelimit.Event) {
				mu.Lock()
				events = append(events, e)
				mu.Unlock()
			})))
		res, err := l.Acquire(context.Background(), ratelimit.AcquireInput{
			ProjectID: "prj_failopen", RequestID: newRequestID(t), ReserveTokens: 10,
		})
		if err != nil {
			t.Fatalf("Acquire returned error on Redis failure (must fail open, not fail closed): %v", err)
		}
		if !res.Allowed || !res.FailOpen {
			t.Fatalf("result = allowed=%v failOpen=%v, want allowed+failOpen", res.Allowed, res.FailOpen)
		}
		if res.Lease == nil {
			t.Fatal("fail-open result has no lease")
		}
		if res.Error() != nil {
			t.Error("fail-open result produced an error")
		}
		h := res.Headers()
		if h["x-ratelimit-limit-requests"] != "1" || h["x-ratelimit-remaining-requests"] != "1" {
			t.Errorf("fail-open headers = %v", h)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(events) != 1 || events[0].Kind != ratelimit.EventFailOpen || events[0].ProjectID != "prj_failopen" || events[0].Err == nil {
			t.Fatalf("events = %+v, want one fail_open event with err", events)
		}
		if st := l.Stats(); st.FailOpen != 1 || st.Rejected != 0 {
			t.Errorf("stats = %+v, want FailOpen 1", st)
		}
		// Release on a fail-open lease is a no-op that still reports the delta.
		rel, err := res.Lease.Release(context.Background(), ratelimit.ReleaseUsage{Tokens: 20})
		if err != nil {
			t.Fatalf("Release on fail-open lease: %v", err)
		}
		if rel.Delta != 10 {
			t.Errorf("delta = %d, want 20-10=10", rel.Delta)
		}
		if ok, err := res.Lease.Heartbeat(context.Background()); err != nil || !ok {
			t.Errorf("Heartbeat = %v, %v; want true, nil", ok, err)
		}
	})

	t.Run("nil redis store also fails open", func(t *testing.T) {
		var got []ratelimit.Event
		l := ratelimit.New(nil, nil, ratelimit.Config{}, ratelimit.WithObserver(ratelimit.ObserverFunc(func(e ratelimit.Event) {
			got = append(got, e)
		})))
		res, err := l.Acquire(context.Background(), ratelimit.AcquireInput{ProjectID: "prj_nil", RequestID: "req_nil", ReserveTokens: 5})
		if err != nil || !res.Allowed || !res.FailOpen {
			t.Fatalf("res=%+v err=%v, want fail-open", res, err)
		}
		if len(got) != 1 || got[0].Kind != ratelimit.EventFailOpen {
			t.Fatalf("events = %+v", got)
		}
		if _, err := res.Lease.Release(context.Background(), ratelimit.ReleaseUsage{Tokens: 5}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("quota source (PG) failure surfaces as an error, not fail-open", func(t *testing.T) {
		rds := closedRedis(t)
		l := ratelimit.New(rds, ratelimit.QuotaSourceFunc(func(context.Context, string) (ratelimit.Quota, error) {
			return ratelimit.Quota{}, errors.New("pg unavailable")
		}), ratelimit.Config{})
		if _, err := l.Acquire(context.Background(), ratelimit.AcquireInput{ProjectID: "prj_q", RequestID: "req_q"}); err == nil {
			t.Fatal("expected quota source error to surface")
		}
	})

	t.Run("Redis going away mid-request: heartbeat and release fail open", func(t *testing.T) {
		rds, proxy := liveRedisViaProxy(t)
		pid := "prj_midflight_" + newProjectID(t)
		var mu sync.Mutex
		var events []ratelimit.Event
		l := ratelimit.New(rds, staticQuota(ratelimit.DefaultQuota()), ratelimit.Config{},
			ratelimit.WithObserver(ratelimit.ObserverFunc(func(e ratelimit.Event) {
				mu.Lock()
				events = append(events, e)
				mu.Unlock()
			})))
		res, err := l.Acquire(context.Background(), ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 10})
		if err != nil || !res.Allowed || res.FailOpen {
			t.Fatalf("live acquire = %+v err=%v", res, err)
		}
		proxy.Close()
		ok, hbErr := res.Lease.Heartbeat(context.Background())
		if hbErr != nil || !ok {
			t.Errorf("heartbeat with dead redis = %v, %v; want fail-open true, nil", ok, hbErr)
		}
		if _, relErr := res.Lease.Release(context.Background(), ratelimit.ReleaseUsage{Tokens: 10}); relErr != nil {
			t.Errorf("release with dead redis = %v, want nil (fail-open)", relErr)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(events) < 2 {
			t.Errorf("expected fail_open events for heartbeat and release, got %+v", events)
		}
		for _, e := range events {
			if e.Kind != ratelimit.EventFailOpen {
				t.Errorf("event kind = %q, want fail_open", e.Kind)
			}
		}
		if st := l.Stats(); st.FailOpen < 2 {
			t.Errorf("Stats().FailOpen = %d, want >= 2", st.FailOpen)
		}
	})
}
