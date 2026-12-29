package ratelimit_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/apikey"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// personalFixture builds an isolated (org, user) pair with cleanup of both the
// personal quota counter keys and the config cache key on the shared Redis.
func personalFixture(t *testing.T, rds *redis.Redis) (orgID, userID string) {
	t.Helper()
	suffix := newProjectID(t)
	orgID = "org_pq_" + suffix
	userID = "usr_pq_" + suffix
	t.Cleanup(func() {
		ctx := context.Background()
		keys := []string{apikey.PersonalQuotaCacheKey(orgID, userID)}
		var cur uint64
		for {
			ks, next, err := rds.ScanCtx(ctx, cur, ratelimit.PersonalQuotaPrefix(orgID, userID)+"*", 500)
			if err != nil {
				break
			}
			keys = append(keys, ks...)
			if next == 0 {
				break
			}
			cur = next
		}
		_, _ = rds.DelCtx(ctx, keys...)
	})
	return orgID, userID
}

func personalSource(quotaMicro int64) ratelimit.PersonalQuotaSource {
	return ratelimit.PersonalQuotaSourceFunc(func(context.Context, string, string) (int64, error) {
		return quotaMicro, nil
	})
}

// T-PQ-02/T-PQ-03: the personal pt counter key is
// quota:personal:<org_id>:<user_id>:<yyyymm> (UTC natural month, same month
// boundary as the project monthly key); the platform default is 200 pt.
func TestPersonalQuota_KeyNamingAndDefaults(t *testing.T) {
	t.Parallel()
	if ratelimit.DefaultPersonalQuotaMicro != 200_000_000 {
		t.Fatalf("DefaultPersonalQuotaMicro = %d, want 200000000 (200 pt)", ratelimit.DefaultPersonalQuotaMicro)
	}
	ts := time.Date(2026, 12, 15, 10, 30, 0, 0, time.UTC)
	if got := ratelimit.PersonalQuotaKey("org_a", "usr_b", ts); got != "quota:personal:org_a:usr_b:202612" {
		t.Errorf("PersonalQuotaKey = %q", got)
	}
	// A non-UTC timestamp maps to the UTC month.
	loc := time.FixedZone("UTC+8", 8*3600)
	if got := ratelimit.PersonalQuotaKey("org_a", "usr_b", time.Date(2027, 1, 1, 3, 0, 0, 0, loc)); got != "quota:personal:org_a:usr_b:202612" {
		t.Errorf("PersonalQuotaKey(non-UTC) = %q, want 202612", got)
	}
	// The config cache key is distinct from the monthly usage counter key.
	if got := apikey.PersonalQuotaCacheKey("org_a", "usr_b"); got != "quota:personal:cfg:org_a:usr_b" {
		t.Errorf("PersonalQuotaCacheKey = %q", got)
	}

	// Config defaults: 200 pt when omitted.
	l := ratelimit.New(nil, nil, ratelimit.Config{})
	if got := l.Config().DefaultPersonalQuotaMicro; got != 200_000_000 {
		t.Errorf("Config().DefaultPersonalQuotaMicro = %d, want 200000000", got)
	}
	l2 := ratelimit.New(nil, nil, ratelimit.Config{DefaultPersonalQuotaMicro: 50_000_000})
	if got := l2.Config().DefaultPersonalQuotaMicro; got != 50_000_000 {
		t.Errorf("overridden DefaultPersonalQuotaMicro = %d, want 50000000", got)
	}
}

// T-PQ-02/T-PQ-03: the personal pt dimension is decided after concurrency →
// RPM → TPM → project monthly quota in the same Lua script; a personal
// rejection rolls back every earlier reservation; release reconciles the
// personal counter by actual pt - reserved pt (may be negative).
func TestPersonalQuota_DimensionOrderRollbackAndRelease(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("personal rejection rolls back earlier dimensions and keeps project rejection unchanged", func(t *testing.T) {
		rds := sharedRDS(t)
		pid := newProjectID(t)
		cleanupProject(t, rds, pid)
		orgID, userID := personalFixture(t, rds)

		q := ratelimit.Quota{RPM: 100, TPM: 100000, Concurrency: 10, MonthlyTokenQuota: 100000}
		l := ratelimit.New(rds, staticQuota(q), ratelimit.Config{
			DefaultPersonalQuotaMicro: 500,
		})

		// First request: reserve 10 tokens / 500 pt -> fills the 500 micro-pt quota.
		first := mustAcquire(t, l, ratelimit.AcquireInput{
			ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 10,
			Personal: &ratelimit.PersonalLimit{OrgID: orgID, UserID: userID, ReservePTMicro: 500},
		})
		if !first.Allowed {
			t.Fatalf("first rejected: %s", first.Dimension)
		}
		pkey := ratelimit.PersonalQuotaKey(orgID, userID, time.Now())
		if got := redisInt(t, rds, pkey); got != 500 {
			t.Fatalf("personal counter after reserve = %d, want 500", got)
		}

		// Second request: personal pt exhausted (500 + 1 > 500); project dims pass.
		second := mustAcquire(t, l, ratelimit.AcquireInput{
			ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 10,
			Personal: &ratelimit.PersonalLimit{OrgID: orgID, UserID: userID, ReservePTMicro: 1},
		})
		if second.Allowed || second.Dimension != ratelimit.DimensionPersonalQuota {
			t.Fatalf("second = allowed=%v dim=%s, want personal_quota rejection", second.Allowed, second.Dimension)
		}
		if second.RetryAfterMs != 0 {
			t.Errorf("personal RetryAfterMs = %d, want 0", second.RetryAfterMs)
		}
		// Rollback: nothing reserved in any earlier dimension.
		if n := redisInt(t, rds, ratelimit.ConcurrencyKey(pid)); n != 1 {
			t.Errorf("concurrency after personal rejection = %d, want 1 (only first lease)", n)
		}
		if n := redisZCard(t, rds, ratelimit.RPMKey(pid)); n != 1 {
			t.Errorf("RPM ZSET after personal rejection = %d, want 1", n)
		}
		if n := redisInt(t, rds, ratelimit.TPMTotalKey(pid)); n != 10 {
			t.Errorf("TPM total after personal rejection = %d, want 10", n)
		}
		if n := redisInt(t, rds, ratelimit.MonthlyQuotaKey(pid, time.Now())); n != 10 {
			t.Errorf("monthly counter after personal rejection = %d, want 10", n)
		}
		if n := redisInt(t, rds, pkey); n != 500 {
			t.Errorf("personal counter after rejection = %d, want 500", n)
		}

		// Error envelope: 429 quota_exceeded, message distinguishes personal
		// from project monthly, no Retry-After, x-should-retry false, project
		// x-ratelimit-* headers.
		e := second.Error()
		if e == nil {
			t.Fatal("Error() = nil")
		}
		if e.Status != 429 || e.Code != "quota_exceeded" || e.Type != "rate_limit_error" {
			t.Errorf("error = status %d code %q type %q", e.Status, e.Code, e.Type)
		}
		if contains(e.Message, "Monthly token quota") {
			t.Errorf("personal message must not read like project monthly: %q", e.Message)
		}
		if !contains(e.Message, "Personal quota exceeded") || !contains(e.Message, "personal quota limit is 0.0005 pt") {
			t.Errorf("message = %q, want personal quota dimension and limit", e.Message)
		}
		h := second.Headers()
		if _, ok := h["Retry-After"]; ok {
			t.Errorf("personal quota_exceeded must not carry Retry-After: %v", h)
		}
		if _, ok := h["retry-after-ms"]; ok {
			t.Errorf("personal quota_exceeded must not carry retry-after-ms: %v", h)
		}
		if h["x-should-retry"] != "false" {
			t.Errorf("x-should-retry = %q, want false", h["x-should-retry"])
		}
		if h["x-ratelimit-limit-requests"] != "100" || h["x-ratelimit-limit-tokens"] != "100000" || h["x-ratelimit-remaining-requests"] != "99" {
			t.Errorf("x-ratelimit-* headers must stay project-scoped: %v", h)
		}
		if _, ok := e.Headers["Retry-After"]; ok {
			t.Errorf("error headers carry Retry-After: %v", e.Headers)
		}

		// Release reconciles tokens and pt: reserve 500 pt -> actual 200 pt.
		rel, err := first.Lease.Release(ctx, ratelimit.ReleaseUsage{Tokens: 5, PTMicro: 200})
		if err != nil {
			t.Fatalf("Release: %v", err)
		}
		if rel.MonthlyTokens != 5 || rel.PersonalPTMicro != 200 {
			t.Errorf("release result = %+v, want monthly 5 personal 200", rel)
		}
		if got := redisInt(t, rds, pkey); got != 200 {
			t.Errorf("personal counter after release = %d, want 200", got)
		}

		// Project quota rejection still happens first with its own message
		// (the first request already left 5 tokens on the monthly counter).
		l2 := ratelimit.New(rds, staticQuota(ratelimit.Quota{RPM: 100, TPM: 100000, Concurrency: 10, MonthlyTokenQuota: 105}), ratelimit.Config{
			DefaultPersonalQuotaMicro: 500,
		})
		p1 := mustAcquire(t, l2, ratelimit.AcquireInput{
			ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 100,
			Personal: &ratelimit.PersonalLimit{OrgID: orgID, UserID: userID, ReservePTMicro: 300},
		})
		if !p1.Allowed {
			t.Fatalf("project fill rejected: %s", p1.Dimension)
		}
		// Both project monthly (5+100+10>105) and personal (200+301>500) would
		// reject: the project monthly dimension comes first.
		p2 := mustAcquire(t, l2, ratelimit.AcquireInput{
			ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 10,
			Personal: &ratelimit.PersonalLimit{OrgID: orgID, UserID: userID, ReservePTMicro: 301},
		})
		if p2.Allowed || p2.Dimension != ratelimit.DimensionMonthlyQuota {
			t.Fatalf("project monthly must precede personal: allowed=%v dim=%s", p2.Allowed, p2.Dimension)
		}
		if pe := p2.Error(); pe == nil || !contains(pe.Message, "Monthly token quota") || contains(pe.Message, "Personal") {
			t.Fatalf("project rejection message changed: %+v", pe)
		}
		// Personal counter untouched by the project rejection: p1's reserve
		// (200 + 300 = 500) is still held.
		if got := redisInt(t, rds, pkey); got != 500 {
			t.Errorf("personal counter after project rejection = %d, want 500", got)
		}
		if _, err := p1.Lease.Release(ctx, ratelimit.ReleaseUsage{Tokens: 100, PTMicro: 300}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("concurrency, RPM and TPM precede the personal dimension", func(t *testing.T) {
		rds := sharedRDS(t)
		orgID, userID := personalFixture(t, rds)

		// RPM=1: second request is rejected by RPM even though the personal
		// quota is exhausted too.
		pidRPM := newProjectID(t)
		cleanupProject(t, rds, pidRPM)
		lRPM := ratelimit.New(rds, staticQuota(ratelimit.Quota{RPM: 1, TPM: 100000, Concurrency: 10, MonthlyTokenQuota: 100000}), ratelimit.Config{DefaultPersonalQuotaMicro: 1})
		r1 := mustAcquire(t, lRPM, ratelimit.AcquireInput{ProjectID: pidRPM, RequestID: newRequestID(t), ReserveTokens: 1,
			Personal: &ratelimit.PersonalLimit{OrgID: orgID, UserID: userID, ReservePTMicro: 1}})
		if !r1.Allowed {
			t.Fatalf("first rejected: %s", r1.Dimension)
		}
		r2 := mustAcquire(t, lRPM, ratelimit.AcquireInput{ProjectID: pidRPM, RequestID: newRequestID(t), ReserveTokens: 1,
			Personal: &ratelimit.PersonalLimit{OrgID: orgID, UserID: userID, ReservePTMicro: 1}})
		if r2.Allowed || r2.Dimension != ratelimit.DimensionRPM {
			t.Fatalf("RPM must precede personal: allowed=%v dim=%s", r2.Allowed, r2.Dimension)
		}
		if _, err := r1.Lease.Release(ctx, ratelimit.ReleaseUsage{Tokens: 1, PTMicro: 0}); err != nil {
			t.Fatal(err)
		}

		// Concurrency=1: a held lease rejects the next request by concurrency.
		pidConc := newProjectID(t)
		cleanupProject(t, rds, pidConc)
		lConc := ratelimit.New(rds, staticQuota(ratelimit.Quota{RPM: 100, TPM: 100000, Concurrency: 1, MonthlyTokenQuota: 100000}), ratelimit.Config{DefaultPersonalQuotaMicro: 1})
		c1 := mustAcquire(t, lConc, ratelimit.AcquireInput{ProjectID: pidConc, RequestID: newRequestID(t), ReserveTokens: 1,
			Personal: &ratelimit.PersonalLimit{OrgID: orgID, UserID: userID, ReservePTMicro: 1}})
		if !c1.Allowed {
			t.Fatalf("hold rejected: %s", c1.Dimension)
		}
		c2 := mustAcquire(t, lConc, ratelimit.AcquireInput{ProjectID: pidConc, RequestID: newRequestID(t), ReserveTokens: 1,
			Personal: &ratelimit.PersonalLimit{OrgID: orgID, UserID: userID, ReservePTMicro: 1}})
		if c2.Allowed || c2.Dimension != ratelimit.DimensionConcurrency {
			t.Fatalf("concurrency must precede personal: allowed=%v dim=%s", c2.Allowed, c2.Dimension)
		}
		if _, err := c1.Lease.Release(ctx, ratelimit.ReleaseUsage{Tokens: 1, PTMicro: 0}); err != nil {
			t.Fatal(err)
		}

		// TPM=10: a request reserving 20 tokens is rejected by TPM.
		pidTPM := newProjectID(t)
		cleanupProject(t, rds, pidTPM)
		lTPM := ratelimit.New(rds, staticQuota(ratelimit.Quota{RPM: 100, TPM: 10, Concurrency: 10, MonthlyTokenQuota: 100000}), ratelimit.Config{DefaultPersonalQuotaMicro: 1})
		t1 := mustAcquire(t, lTPM, ratelimit.AcquireInput{ProjectID: pidTPM, RequestID: newRequestID(t), ReserveTokens: 20,
			Personal: &ratelimit.PersonalLimit{OrgID: orgID, UserID: userID, ReservePTMicro: 1}})
		if t1.Allowed || t1.Dimension != ratelimit.DimensionTPM {
			t.Fatalf("TPM must precede personal: allowed=%v dim=%s", t1.Allowed, t1.Dimension)
		}
	})

	t.Run("UTC month rollover: previous month personal counter is not counted", func(t *testing.T) {
		rds := sharedRDS(t)
		pid := newProjectID(t)
		cleanupProject(t, rds, pid)
		orgID, userID := personalFixture(t, rds)
		now := time.UnixMilli(redisNowMs(t, rds)).UTC()
		prevKey := ratelimit.PersonalQuotaKey(orgID, userID, now.AddDate(0, -1, 0))
		curKey := ratelimit.PersonalQuotaKey(orgID, userID, now)
		if err := rds.SetexCtx(ctx, prevKey, "1000000", 3600); err != nil {
			t.Fatal(err)
		}
		l := ratelimit.New(rds, staticQuota(ratelimit.Quota{RPM: 10, TPM: 1000, Concurrency: 5, MonthlyTokenQuota: 1000}), ratelimit.Config{DefaultPersonalQuotaMicro: 500})
		res := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 10,
			Personal: &ratelimit.PersonalLimit{OrgID: orgID, UserID: userID, ReservePTMicro: 400}})
		if !res.Allowed {
			t.Fatalf("rejected in new month: %s", res.Dimension)
		}
		if got := redisInt(t, rds, curKey); got != 400 {
			t.Errorf("current month personal = %d, want 400", got)
		}
		if got := redisInt(t, rds, prevKey); got != 1_000_000 {
			t.Errorf("previous month personal changed: %d", got)
		}
		expiry := ratelimit.QuotaMonthExpiry(now)
		wantTTL := int64(time.Until(expiry).Milliseconds())
		if ttl := redisPttlMs(t, rds, curKey); ttl < wantTTL-3000 || ttl > wantTTL+3000 {
			t.Errorf("personal key PTTL = %dms, want ~%dms (to %s)", ttl, wantTTL, expiry.Format(time.RFC3339))
		}
		if _, err := res.Lease.Release(ctx, ratelimit.ReleaseUsage{Tokens: 10, PTMicro: 400}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("nil Personal skips the personal dimension and never touches its counter", func(t *testing.T) {
		rds := sharedRDS(t)
		pid := newProjectID(t)
		cleanupProject(t, rds, pid)
		orgID, userID := personalFixture(t, rds)
		l := ratelimit.New(rds, staticQuota(ratelimit.Quota{RPM: 100, TPM: 100000, Concurrency: 10, MonthlyTokenQuota: 100000}), ratelimit.Config{})
		res := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 10})
		if !res.Allowed {
			t.Fatalf("rejected: %s", res.Dimension)
		}
		if _, err := res.Lease.Release(ctx, ratelimit.ReleaseUsage{Tokens: 10, PTMicro: 999}); err != nil {
			t.Fatal(err)
		}
		// No personal key was created for any member.
		if exists, err := rds.ExistsCtx(ctx, ratelimit.PersonalQuotaKey(orgID, userID, time.Now())); err != nil || exists {
			t.Errorf("project-key release touched a personal key: exists=%v err=%v", exists, err)
		}
	})
}

// T-PQ-03: release applies actualPT - reservedPT (negative and positive
// deltas), clamps a negative counter at zero, and handles a zero token delta
// while still correcting pt.
func TestPersonalQuota_ReleaseDeltaCorrectsAndClamps(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	rds := sharedRDS(t)
	pid := newProjectID(t)
	cleanupProject(t, rds, pid)
	orgID, userID := personalFixture(t, rds)
	l := ratelimit.New(rds, staticQuota(ratelimit.Quota{RPM: 100, TPM: 100000, Concurrency: 10, MonthlyTokenQuota: 100000}), ratelimit.Config{DefaultPersonalQuotaMicro: 2000})
	pkey := ratelimit.PersonalQuotaKey(orgID, userID, time.Now())

	// Reserve 400, actual 100 -> negative delta -300.
	res := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 10,
		Personal: &ratelimit.PersonalLimit{OrgID: orgID, UserID: userID, ReservePTMicro: 400}})
	if !res.Allowed {
		t.Fatalf("rejected: %s", res.Dimension)
	}
	rel, err := res.Lease.Release(ctx, ratelimit.ReleaseUsage{Tokens: 10, PTMicro: 100})
	if err != nil {
		t.Fatal(err)
	}
	if rel.PersonalPTMicro != 100 {
		t.Errorf("PersonalPTMicro = %d, want 100", rel.PersonalPTMicro)
	}

	// Reserve 400 (counter 500), actual 600 -> positive delta +200 -> 700.
	res2 := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 10,
		Personal: &ratelimit.PersonalLimit{OrgID: orgID, UserID: userID, ReservePTMicro: 400}})
	if !res2.Allowed {
		t.Fatalf("second rejected: %s", res2.Dimension)
	}
	rel2, err := res2.Lease.Release(ctx, ratelimit.ReleaseUsage{Tokens: 10, PTMicro: 600})
	if err != nil {
		t.Fatal(err)
	}
	if rel2.PersonalPTMicro != 700 {
		t.Errorf("PersonalPTMicro = %d, want 700", rel2.PersonalPTMicro)
	}

	// Same token count (delta tokens 0) but pt correction still applies:
	// reserve 400 (counter 1100), actual 50 -> 750.
	res3 := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 10,
		Personal: &ratelimit.PersonalLimit{OrgID: orgID, UserID: userID, ReservePTMicro: 400}})
	if !res3.Allowed {
		t.Fatalf("third rejected: %s", res3.Dimension)
	}
	rel3, err := res3.Lease.Release(ctx, ratelimit.ReleaseUsage{Tokens: 10, PTMicro: 50})
	if err != nil {
		t.Fatal(err)
	}
	if rel3.PersonalPTMicro != 750 {
		t.Errorf("PersonalPTMicro = %d, want 750", rel3.PersonalPTMicro)
	}

	// Counter is clamped at zero when a negative delta would drive it below.
	if _, err := rds.DoCtx(ctx, "SET", pkey, "0"); err != nil {
		t.Fatal(err)
	}
	res4 := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 10,
		Personal: &ratelimit.PersonalLimit{OrgID: orgID, UserID: userID, ReservePTMicro: 200}})
	if !res4.Allowed {
		t.Fatalf("fourth rejected: %s", res4.Dimension)
	}
	if _, err := rds.DoCtx(ctx, "SET", pkey, "0"); err != nil { // simulate daily reconcile having zeroed it
		t.Fatal(err)
	}
	rel4, err := res4.Lease.Release(ctx, ratelimit.ReleaseUsage{Tokens: 10, PTMicro: 100})
	if err != nil {
		t.Fatal(err)
	}
	if rel4.PersonalPTMicro != 0 {
		t.Errorf("PersonalPTMicro = %d, want clamped 0", rel4.PersonalPTMicro)
	}
	if got := redisInt(t, rds, pkey); got != 0 {
		t.Errorf("clamped personal counter = %d, want 0", got)
	}
}

// T-PQ-02: zero personal quota forbids calls (used + reserve > 0).
func TestPersonalQuota_ZeroQuotaRejects(t *testing.T) {
	t.Parallel()
	rds := sharedRDS(t)
	pid := newProjectID(t)
	cleanupProject(t, rds, pid)
	orgID, userID := personalFixture(t, rds)
	// Use a source reporting an explicit 0 quota.
	lz := ratelimit.New(rds, staticQuota(ratelimit.Quota{RPM: 100, TPM: 100000, Concurrency: 10, MonthlyTokenQuota: 100000}), ratelimit.Config{},
		ratelimit.WithPersonalQuotaSource(personalSource(0)))
	res := mustAcquire(t, lz, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 10,
		Personal: &ratelimit.PersonalLimit{OrgID: orgID, UserID: userID, ReservePTMicro: 1}})
	if res.Allowed || res.Dimension != ratelimit.DimensionPersonalQuota {
		t.Fatalf("zero quota = allowed=%v dim=%s, want personal_quota rejection", res.Allowed, res.Dimension)
	}
	if pe := res.Error(); pe == nil || !contains(pe.Message, "personal quota limit is 0 pt") {
		t.Fatalf("zero quota message = %+v", pe)
	}
}

// T-PQ-03: many goroutines against one member's personal quota never overshoot
// floor(quota / reserve) reservations (single Lua atomicity).
func TestPersonalQuota_ConcurrencyInvariant(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	rds := sharedRDS(t)
	pid := newProjectID(t)
	cleanupProject(t, rds, pid)
	orgID, userID := personalFixture(t, rds)
	const quota = 1000
	const reserve = 100
	const workers = 50
	l := ratelimit.New(rds, staticQuota(ratelimit.Quota{RPM: 100000, TPM: 100000000, Concurrency: 1000, MonthlyTokenQuota: 100000000}), ratelimit.Config{
		DefaultPersonalQuotaMicro: quota,
	})
	var allowed, rejected atomic.Int64
	var mu sync.Mutex
	var leases []*ratelimit.Lease
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			res, err := l.Acquire(ctx, ratelimit.AcquireInput{
				ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 1,
				Personal: &ratelimit.PersonalLimit{OrgID: orgID, UserID: userID, ReservePTMicro: reserve},
			})
			if err != nil {
				t.Errorf("Acquire: %v", err)
				return
			}
			if res.Allowed {
				allowed.Add(1)
				mu.Lock()
				leases = append(leases, res.Lease)
				mu.Unlock()
			} else {
				if res.Dimension != ratelimit.DimensionPersonalQuota {
					t.Errorf("rejected dimension = %s, want personal_quota", res.Dimension)
				}
				rejected.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if allowed.Load() != quota/reserve {
		t.Errorf("allowed = %d, want exactly %d", allowed.Load(), quota/reserve)
	}
	if rejected.Load() != workers-quota/reserve {
		t.Errorf("rejected = %d, want %d", rejected.Load(), workers-quota/reserve)
	}
	pkey := ratelimit.PersonalQuotaKey(orgID, userID, time.Now())
	if got := redisInt(t, rds, pkey); got != quota {
		t.Errorf("personal counter = %d, want %d", got, quota)
	}
	// Releasing actual 0 pt frees the whole reservation; the next 10 fit again.
	for _, le := range leases {
		if _, err := le.Release(ctx, ratelimit.ReleaseUsage{Tokens: 1, PTMicro: 0}); err != nil {
			t.Fatal(err)
		}
	}
	if got := redisInt(t, rds, pkey); got != 0 {
		t.Errorf("personal counter after zero-actual releases = %d, want 0", got)
	}
	for i := 0; i < quota/reserve; i++ {
		res := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 1,
			Personal: &ratelimit.PersonalLimit{OrgID: orgID, UserID: userID, ReservePTMicro: reserve}})
		if !res.Allowed {
			t.Fatalf("reacquire %d rejected: %s", i, res.Dimension)
		}
	}
	if got := redisInt(t, rds, pkey); got != quota {
		t.Errorf("personal counter after reacquire = %d, want %d", got, quota)
	}
}

// T-PQ-03: Redis unavailable with the personal dimension enabled fails open
// (allowed + fail_open event) and Release is a no-op.
func TestPersonalQuota_FailOpenOnRedisUnavailable(t *testing.T) {
	t.Parallel()
	rds := closedRedis(t)
	var got []ratelimit.Event
	l := ratelimit.New(rds, staticQuota(ratelimit.Quota{RPM: 1, TPM: 100, Concurrency: 1, MonthlyTokenQuota: 100}), ratelimit.Config{
		DefaultPersonalQuotaMicro: 1,
	}, ratelimit.WithObserver(ratelimit.ObserverFunc(func(e ratelimit.Event) {
		got = append(got, e)
	})))
	res, err := l.Acquire(context.Background(), ratelimit.AcquireInput{
		ProjectID: "prj_pq_failopen", RequestID: newRequestID(t), ReserveTokens: 10,
		Personal: &ratelimit.PersonalLimit{OrgID: "org_x", UserID: "usr_x", ReservePTMicro: 10},
	})
	if err != nil {
		t.Fatalf("Acquire returned error on Redis failure (must fail open): %v", err)
	}
	if !res.Allowed || !res.FailOpen {
		t.Fatalf("result = allowed=%v failOpen=%v, want fail-open", res.Allowed, res.FailOpen)
	}
	if len(got) != 1 || got[0].Kind != ratelimit.EventFailOpen {
		t.Fatalf("events = %+v, want one fail_open event", got)
	}
	if _, err := res.Lease.Release(context.Background(), ratelimit.ReleaseUsage{Tokens: 10, PTMicro: 5}); err != nil {
		t.Fatalf("Release on fail-open lease: %v", err)
	}
	if st := l.Stats(); st.FailOpen != 1 {
		t.Errorf("Stats().FailOpen = %d, want 1", st.FailOpen)
	}
}

// T-PQ-02: a personal quota source (PG) failure surfaces as an error, not
// fail-open (mirrors the project quota source contract).
func TestPersonalQuota_SourceErrorSurfaces(t *testing.T) {
	t.Parallel()
	rds := sharedRDS(t)
	l := ratelimit.New(rds, staticQuota(ratelimit.Quota{RPM: 100, TPM: 100000, Concurrency: 10, MonthlyTokenQuota: 100000}), ratelimit.Config{},
		ratelimit.WithPersonalQuotaSource(ratelimit.PersonalQuotaSourceFunc(func(context.Context, string, string) (int64, error) {
			return 0, errors.New("pg unavailable")
		})))
	if _, err := l.Acquire(context.Background(), ratelimit.AcquireInput{
		ProjectID: newProjectID(t), RequestID: newRequestID(t), ReserveTokens: 1,
		Personal: &ratelimit.PersonalLimit{OrgID: "org_x", UserID: "usr_x", ReservePTMicro: 1},
	}); err == nil {
		t.Fatal("expected personal quota source error to surface")
	}
	// Invalid personal input is rejected before any Redis call.
	l2 := ratelimit.New(rds, nil, ratelimit.Config{})
	for _, p := range []*ratelimit.PersonalLimit{
		{OrgID: "", UserID: "usr_x", ReservePTMicro: 1},
		{OrgID: "org_x", UserID: "", ReservePTMicro: 1},
	} {
		if _, err := l2.Acquire(context.Background(), ratelimit.AcquireInput{ProjectID: "p", RequestID: "r", Personal: p}); !errorsIs(err, ratelimit.ErrInvalidInput) {
			t.Errorf("Acquire with incomplete personal limit err = %v, want ErrInvalidInput", err)
		}
	}
}

// T-PQ-02: the error message names the personal quota dimension and the
// configured limit in pt; the project default of 200 pt renders as "200 pt".
func TestPersonalQuota_ErrorMessageFormatting(t *testing.T) {
	t.Parallel()
	rds := sharedRDS(t)
	pid := newProjectID(t)
	cleanupProject(t, rds, pid)
	orgID, userID := personalFixture(t, rds)

	// Default 200 pt from Config (nil source).
	l := ratelimit.New(rds, staticQuota(ratelimit.Quota{RPM: 10, TPM: 100000, Concurrency: 5, MonthlyTokenQuota: 100000}), ratelimit.Config{})
	pkey := ratelimit.PersonalQuotaKey(orgID, userID, time.Now())
	if err := rds.SetexCtx(context.Background(), pkey, "199999900", 3600); err != nil {
		t.Fatal(err)
	}
	res := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 10,
		Personal: &ratelimit.PersonalLimit{OrgID: orgID, UserID: userID, ReservePTMicro: 131}})
	if res.Allowed || res.Dimension != ratelimit.DimensionPersonalQuota {
		t.Fatalf("expected personal rejection, got allowed=%v dim=%s", res.Allowed, res.Dimension)
	}
	e := res.Error()
	if e == nil || e.Status != 429 || e.Code != "quota_exceeded" {
		t.Fatalf("error = %+v, want 429 quota_exceeded", e)
	}
	if e.Message != "Personal quota exceeded: monthly personal quota limit is 200 pt" {
		t.Errorf("message = %q, want personal quota dimension and 200 pt limit", e.Message)
	}
	if e.RetryAfter != 0 {
		t.Errorf("RetryAfter = %d, want 0", e.RetryAfter)
	}
	if e.Headers["x-should-retry"] != "false" {
		t.Errorf("x-should-retry = %q", e.Headers["x-should-retry"])
	}
	if _, ok := e.Headers["Retry-After"]; ok {
		t.Errorf("Retry-After must be absent: %v", e.Headers)
	}
	if project := (&ratelimit.Result{Allowed: false, Dimension: ratelimit.DimensionMonthlyQuota, Quota: ratelimit.Quota{MonthlyTokenQuota: 500}}).Error(); project == nil ||
		contains(project.Message, "Personal") {
		t.Fatalf("project monthly message must not mention personal: %+v", project)
	}
}

// T-PQ-02/T-PQ-03: PGPersonalQuotaSource resolves the member's effective
// quota (row value, explicit 0, or the 200 pt platform default), caches it
// under quota:personal:cfg:<org_id>:<user_id> with a short TTL, and PG stays
// authoritative (invalidation and Redis-down fallback).
func TestPGPersonalQuotaSource_RowDefaultCacheAndFallback(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	rds := sharedRDS(t)
	ctx := context.Background()
	orgID, userID := personalFixture(t, rds)
	otherUser := "usr_pq_other_" + newProjectID(t)
	t.Cleanup(func() { _, _ = rds.DelCtx(ctx, apikey.PersonalQuotaCacheKey(orgID, otherUser)) })

	if _, err := db.Exec(`INSERT INTO users (user_id, email, password_hash, status) VALUES ($1, $2, 'x', 'active'), ($3, $4, 'x', 'active')`,
		userID, userID+"@example.com", otherUser, otherUser+"@example.com"); err != nil {
		t.Fatalf("seed users: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO organizations (id, name, status) VALUES ($1, 'Org', 'active')`, orgID); err != nil {
		t.Fatalf("seed org: %v", err)
	}
	for i, uid := range []string{userID, otherUser} {
		if _, err := db.Exec(`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ($1, $2, $3, 'viewer', 'active')`,
			"mem_"+uid, uid, orgID); err != nil {
			t.Fatalf("seed membership %d: %v", i, err)
		}
	}

	src := ratelimit.NewPGPersonalQuotaSource(db, rds, ratelimit.DefaultPersonalQuotaMicro, 5*time.Second)

	// Missing row -> platform default 200 pt.
	got, err := src.PersonalQuota(ctx, orgID, userID)
	if err != nil || got != 200_000_000 {
		t.Fatalf("default personal quota = %d (err %v), want 200000000", got, err)
	}
	// Cache entry holds the micro-pt string with a short PX TTL.
	key := apikey.PersonalQuotaCacheKey(orgID, userID)
	if v := redisGet(t, rds, key); v != "200000000" {
		t.Errorf("cache value = %q, want 200000000", v)
	}
	if ttl := redisPttlMs(t, rds, key); ttl <= 0 || ttl > 5000 {
		t.Errorf("cache PTTL = %dms, want in (0, 5000]", ttl)
	}

	// An explicit row (including 0) wins.
	if _, err := db.Exec(`INSERT INTO personal_quotas (org_id, user_id, monthly_pt_micro, updated_by) VALUES ($1, $2, 300000000, 'usr_admin')`, orgID, userID); err != nil {
		t.Fatalf("insert personal_quotas: %v", err)
	}
	apikey.NewGatewayCache(nil, rds).InvalidatePersonalQuota(ctx, orgID, userID)
	got, err = src.PersonalQuota(ctx, orgID, userID)
	if err != nil || got != 300_000_000 {
		t.Fatalf("row personal quota = %d (err %v), want 300000000", got, err)
	}
	if v := redisGet(t, rds, key); v != "300000000" {
		t.Errorf("cache value after row = %q, want 300000000", v)
	}

	// Inside the cache TTL the old value is served; invalidation makes the
	// DB update take effect immediately.
	if _, err := db.Exec(`UPDATE personal_quotas SET monthly_pt_micro = 0 WHERE org_id = $1 AND user_id = $2`, orgID, userID); err != nil {
		t.Fatal(err)
	}
	if got, _ = src.PersonalQuota(ctx, orgID, userID); got != 300_000_000 {
		t.Errorf("cached personal quota = %d, want stale 300000000 before invalidation", got)
	}
	apikey.NewGatewayCache(nil, rds).InvalidatePersonalQuota(ctx, orgID, userID)
	if got, err = src.PersonalQuota(ctx, orgID, userID); err != nil || got != 0 {
		t.Errorf("explicit zero personal quota = %d (err %v), want 0 (forbids calls)", got, err)
	}

	// Redis unavailable: read/write failures fall back to PG (authoritative).
	downRDS := closedRedis(t)
	srcDown := ratelimit.NewPGPersonalQuotaSource(db, downRDS, ratelimit.DefaultPersonalQuotaMicro, 5*time.Second)
	if got, err = srcDown.PersonalQuota(ctx, orgID, userID); err != nil || got != 0 {
		t.Errorf("redis-down row quota = %d (err %v), want 0 from PG", got, err)
	}
	if got, err = srcDown.PersonalQuota(ctx, orgID, otherUser); err != nil || got != 200_000_000 {
		t.Errorf("redis-down default quota = %d (err %v), want 200000000 from PG", got, err)
	}

	// A nil DB cannot resolve (source failure surfaces).
	closedDB, _ := dbtest.TempDB(t)
	_ = closedDB.Close()
	srcBad := ratelimit.NewPGPersonalQuotaSource(closedDB, nil, ratelimit.DefaultPersonalQuotaMicro, time.Second)
	if _, err := srcBad.PersonalQuota(ctx, orgID, otherUser); err == nil {
		t.Error("expected error from closed database")
	}
}

// T-PQ-02 (M5): quota 0 forbids every call, even when the reservation is 0 pt
// (e.g. no current price version); being exactly at quota with a zero
// reservation also rejects (exhausted = used >= quota); being below quota with
// a zero reservation still allows. 不扣预算模型 (multiplier 0) skip the
// dimension entirely via Personal = nil and remain allowed at quota 0.
func TestPersonalQuota_ZeroQuotaAndZeroReserveRejects(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	rds := sharedRDS(t)
	pid := newProjectID(t)
	cleanupProject(t, rds, pid)
	orgID, userID := personalFixture(t, rds)
	limit := ratelimit.Quota{RPM: 100, TPM: 100000, Concurrency: 10, MonthlyTokenQuota: 100000}

	// Quota 0 + zero reservation -> rejected (personal dimension).
	zero := ratelimit.New(rds, staticQuota(limit), ratelimit.Config{},
		ratelimit.WithPersonalQuotaSource(personalSource(0)))
	res := mustAcquire(t, zero, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 10,
		Personal: &ratelimit.PersonalLimit{OrgID: orgID, UserID: userID, ReservePTMicro: 0}})
	if res.Allowed || res.Dimension != ratelimit.DimensionPersonalQuota {
		t.Fatalf("quota 0 + zero reserve = allowed=%v dim=%s, want rejected personal_quota", res.Allowed, res.Dimension)
	}
	if exists, err := rds.ExistsCtx(ctx, ratelimit.PersonalQuotaKey(orgID, userID, time.Now().UTC())); err != nil || exists {
		t.Fatalf("rejected zero-reserve call created a personal counter key (exists=%v err=%v)", exists, err)
	}

	// used == quota with zero reservation -> rejected.
	quota := int64(1000)
	l := ratelimit.New(rds, staticQuota(limit), ratelimit.Config{},
		ratelimit.WithPersonalQuotaSource(personalSource(quota)))
	// Seed the counter at exactly quota for the current UTC month.
	month := time.Now().UTC().Format("200601")
	pkey := ratelimit.PersonalQuotaKey(orgID, userID, time.Now().UTC())
	if pkey != "quota:personal:"+orgID+":"+userID+":"+month {
		t.Fatalf("personal key = %q, unexpected format", pkey)
	}
	t.Cleanup(func() { _, _ = rds.DelCtx(ctx, pkey) })
	if err := rds.SetexCtx(ctx, pkey, "1000", 3600); err != nil {
		t.Fatal(err)
	}
	res = mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 10,
		Personal: &ratelimit.PersonalLimit{OrgID: orgID, UserID: userID, ReservePTMicro: 0}})
	if res.Allowed || res.Dimension != ratelimit.DimensionPersonalQuota {
		t.Fatalf("used == quota + zero reserve = allowed=%v dim=%s, want rejected personal_quota", res.Allowed, res.Dimension)
	}

	// used < quota with zero reservation -> allowed (and counter unchanged).
	if err := rds.SetexCtx(ctx, pkey, "999", 3600); err != nil {
		t.Fatal(err)
	}
	res = mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 10,
		Personal: &ratelimit.PersonalLimit{OrgID: orgID, UserID: userID, ReservePTMicro: 0}})
	if !res.Allowed {
		t.Fatalf("used < quota + zero reserve rejected: %s", res.Dimension)
	}
	if got := redisInt(t, rds, pkey); got != 999 {
		t.Fatalf("personal counter = %d after zero-reserve allow, want 999 unchanged", got)
	}

	// 不扣预算模型 (Personal = nil) skips the dimension and remains allowed even
	// at quota 0.
	res = mustAcquire(t, zero, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 10})
	if !res.Allowed {
		t.Fatalf("non-budget model (no personal dimension) rejected at quota 0: %s", res.Dimension)
	}
}
