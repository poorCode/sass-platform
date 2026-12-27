package ratelimit_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
)

// seedProject inserts an organization, a project and (optionally) a quotas row.
func seedProject(t *testing.T, db *sql.DB, projectID string, quota *ratelimit.Quota) {
	t.Helper()
	orgID := "org_" + projectID
	if _, err := db.Exec(`INSERT INTO organizations (id, name, status) VALUES ($1, 'Org', 'active')`, orgID); err != nil {
		t.Fatalf("insert org: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO projects (id, org_id, name, status) VALUES ($1, $2, 'Proj', 'active')`, projectID, orgID); err != nil {
		t.Fatalf("insert project: %v", err)
	}
	if quota != nil {
		if _, err := db.Exec(
			`INSERT INTO quotas (org_id, project_id, rpm, tpm, concurrency, monthly_token_quota) VALUES ($1, $2, $3, $4, $5, $6)`,
			orgID, projectID, quota.RPM, quota.TPM, quota.Concurrency, quota.MonthlyTokenQuota,
		); err != nil {
			t.Fatalf("insert quota: %v", err)
		}
	}
}

func TestPGQuotaSource_DefaultInheritanceAndCache(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	rds := sharedRDS(t)
	ctx := context.Background()

	// Project with an explicit quota row.
	withQuota := "prj_quota_row_" + newProjectID(t)
	seedProject(t, db, withQuota, &ratelimit.Quota{RPM: 120, TPM: 5000, Concurrency: 7, MonthlyTokenQuota: 9000})
	// Project without a quotas row inherits the platform default.
	noQuota := "prj_no_row_" + newProjectID(t)
	seedProject(t, db, noQuota, nil)
	cleanupProject(t, rds, withQuota)
	cleanupProject(t, rds, noQuota)

	defaults := ratelimit.DefaultQuota()
	src := ratelimit.NewPGQuotaSource(db, rds, defaults, 5*time.Second)

	got, err := src.Quota(ctx, withQuota)
	if err != nil {
		t.Fatalf("Quota(with row): %v", err)
	}
	if got != (ratelimit.Quota{RPM: 120, TPM: 5000, Concurrency: 7, MonthlyTokenQuota: 9000}) {
		t.Errorf("Quota(with row) = %+v", got)
	}
	got, err = src.Quota(ctx, noQuota)
	if err != nil {
		t.Fatalf("Quota(no row): %v", err)
	}
	if got != defaults {
		t.Errorf("Quota(no row) = %+v, want defaults %+v", got, defaults)
	}

	// The effective quota is cached in Redis (hash quota:cfg:<pid> with TTL).
	fields, err := rds.HgetallCtx(ctx, ratelimit.QuotaCacheKey(withQuota))
	if err != nil {
		t.Fatalf("HGETALL quota cache: %v", err)
	}
	if fields["rpm"] != "120" || fields["tpm"] != "5000" || fields["concurrency"] != "7" || fields["monthly_token_quota"] != "9000" {
		t.Errorf("cached quota fields = %v", fields)
	}
	if ttl := redisPttlMs(t, rds, ratelimit.QuotaCacheKey(withQuota)); ttl <= 0 || ttl > 5000 {
		t.Errorf("quota cache PTTL = %dms, want in (0, 5000]", ttl)
	}

	// Cache hit: update PG directly without invalidation; inside the cache TTL
	// the old value is served from Redis.
	if _, err := db.Exec(`UPDATE quotas SET rpm = 999 WHERE project_id = $1`, withQuota); err != nil {
		t.Fatal(err)
	}
	got, err = src.Quota(ctx, withQuota)
	if err != nil {
		t.Fatal(err)
	}
	if got.RPM != 120 {
		t.Errorf("cached RPM = %d, want 120 before TTL/invalidation", got.RPM)
	}

	// Explicit invalidation (what PATCH /ops/api/projects/:id/quota does) makes
	// the change take effect immediately for new requests.
	if err := ratelimit.InvalidateQuota(ctx, rds, withQuota); err != nil {
		t.Fatalf("InvalidateQuota: %v", err)
	}
	got, err = src.Quota(ctx, withQuota)
	if err != nil {
		t.Fatal(err)
	}
	if got.RPM != 999 {
		t.Errorf("RPM after invalidation = %d, want 999", got.RPM)
	}
	if err := ratelimit.InvalidateQuota(ctx, nil, withQuota); err != nil {
		t.Errorf("InvalidateQuota(nil rds) = %v, want nil", err)
	}
}

// T-QL-08: lowering a quota does not interrupt in-flight requests (their
// leases stay valid and their release reconciles normally); it only rejects
// subsequent new requests; quota changes take effect immediately for new
// requests once the cache is invalidated.
func TestDecreaseQuota_DoesNotInterruptInFlightOnlyRejectsNew(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	rds := sharedRDS(t)
	ctx := context.Background()

	pid := "prj_decrease_" + newProjectID(t)
	seedProject(t, db, pid, &ratelimit.Quota{RPM: 100, TPM: 100000, Concurrency: 5, MonthlyTokenQuota: 100000})
	cleanupProject(t, rds, pid)

	src := ratelimit.NewPGQuotaSource(db, rds, ratelimit.DefaultQuota(), 5*time.Second)
	l := ratelimit.New(rds, src, ratelimit.Config{})

	// Two in-flight requests under the original concurrency limit of 5.
	inFlight := make([]*ratelimit.Lease, 0, 2)
	for i := 0; i < 2; i++ {
		res := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 100})
		if !res.Allowed {
			t.Fatalf("in-flight acquire %d rejected: %s", i, res.Dimension)
		}
		inFlight = append(inFlight, res.Lease)
	}

	// Owner lowers concurrency to 1 (below the current in-flight count) and
	// invalidates the cache.
	if _, err := db.Exec(`UPDATE quotas SET concurrency = 1 WHERE project_id = $1`, pid); err != nil {
		t.Fatal(err)
	}
	if err := ratelimit.InvalidateQuota(ctx, rds, pid); err != nil {
		t.Fatal(err)
	}

	// New requests are rejected immediately with concurrency_limit_exceeded.
	rejected := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 10})
	if rejected.Allowed || rejected.Dimension != ratelimit.DimensionConcurrency {
		t.Fatalf("new request = allowed=%v dim=%s, want rejected concurrency", rejected.Allowed, rejected.Dimension)
	}
	if rejected.Quota.Concurrency != 1 {
		t.Errorf("Quota used = %+v, want concurrency 1 from DB", rejected.Quota)
	}

	// The in-flight requests are unaffected: heartbeats succeed and releases
	// reconcile normally.
	for _, le := range inFlight {
		if ok, err := le.Heartbeat(ctx); err != nil || !ok {
			t.Errorf("in-flight heartbeat after quota decrease = %v, %v", ok, err)
		}
		if _, err := le.Release(ctx, ratelimit.ReleaseUsage{Tokens: 50}); err != nil {
			t.Errorf("in-flight release after quota decrease: %v", err)
		}
	}
	if n := redisInt(t, rds, ratelimit.ConcurrencyKey(pid)); n != 0 {
		t.Errorf("concurrency = %d after in-flight releases, want 0", n)
	}
	// Once the in-flight leases are gone, new requests resume under the new
	// limit.
	next := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 10})
	if !next.Allowed {
		t.Fatalf("new request after in-flight finished rejected: %s", next.Dimension)
	}
	if _, err := next.Lease.Release(ctx, ratelimit.ReleaseUsage{Tokens: 10}); err != nil {
		t.Fatal(err)
	}
}

func TestPGQuotaSource_RedisDownFallsBackToPG(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	pid := "prj_pg_only_" + newProjectID(t)
	seedProject(t, db, pid, &ratelimit.Quota{RPM: 33, TPM: 4444, Concurrency: 3, MonthlyTokenQuota: 5555})

	// No Redis cache configured.
	src := ratelimit.NewPGQuotaSource(db, nil, ratelimit.DefaultQuota(), time.Second)
	got, err := src.Quota(context.Background(), pid)
	if err != nil {
		t.Fatalf("Quota: %v", err)
	}
	if got != (ratelimit.Quota{RPM: 33, TPM: 4444, Concurrency: 3, MonthlyTokenQuota: 5555}) {
		t.Errorf("Quota = %+v", got)
	}
	// Unknown project inherits defaults.
	got, err = src.Quota(context.Background(), "prj_unknown_x")
	if err != nil {
		t.Fatal(err)
	}
	if got != ratelimit.DefaultQuota() {
		t.Errorf("unknown project quota = %+v, want defaults", got)
	}
	// A nil DB is an error (queried through a closed DB).
	closedDB, _ := dbtest.TempDB(t)
	_ = closedDB.Close()
	src = ratelimit.NewPGQuotaSource(closedDB, nil, ratelimit.DefaultQuota(), time.Second)
	if _, err := src.Quota(context.Background(), pid); err == nil {
		t.Error("expected error from closed database")
	}
}

func TestCatalogVersion_InvalidateAndBump(t *testing.T) {
	t.Parallel()
	rds := sharedRDS(t)
	ctx := context.Background()
	// Work on an isolated key prefix by using the helper on the real key but
	// restoring the previous value in cleanup so concurrent tests are not
	// affected (catalog:version is a global counter).
	prev, _ := rds.GetCtx(ctx, ratelimit.CatalogVersionKey)
	t.Cleanup(func() {
		if prev == "" {
			_, _ = rds.DelCtx(ctx, ratelimit.CatalogVersionKey)
		} else {
			_, _ = rds.DoCtx(ctx, "SET", ratelimit.CatalogVersionKey, prev)
		}
	})

	v1, err := ratelimit.BumpCatalogVersion(ctx, rds)
	if err != nil {
		t.Fatalf("BumpCatalogVersion: %v", err)
	}
	v2, err := ratelimit.BumpCatalogVersion(ctx, rds)
	if err != nil {
		t.Fatalf("BumpCatalogVersion #2: %v", err)
	}
	if v2 != v1+1 {
		t.Errorf("versions = %d then %d, want consecutive", v1, v2)
	}
	if got := redisInt(t, rds, ratelimit.CatalogVersionKey); got != v2 {
		t.Errorf("%s = %d, want %d", ratelimit.CatalogVersionKey, got, v2)
	}
	if _, err := ratelimit.BumpCatalogVersion(ctx, nil); err == nil {
		t.Error("expected error for nil redis")
	}
}

func TestInvalidateQuota_RedisDownReturnsError(t *testing.T) {
	t.Parallel()
	rds := closedRedis(t)
	if err := ratelimit.InvalidateQuota(context.Background(), rds, "prj_x"); err == nil {
		t.Fatal("expected error when redis is unreachable")
	}
}
