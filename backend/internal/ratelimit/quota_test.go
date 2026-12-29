package ratelimit_test

import (
	"context"
	"database/sql"
	"testing"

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

// dbQuotaSource reads the project's effective quota from PG on every call (a
// missing row inherits the platform default). The gateway supplies its
// in-process catalog snapshot as the QuotaSource instead.
func dbQuotaSource(t *testing.T, db *sql.DB) ratelimit.QuotaSource {
	t.Helper()
	return ratelimit.QuotaSourceFunc(func(ctx context.Context, projectID string) (ratelimit.Quota, error) {
		var q ratelimit.Quota
		err := db.QueryRowContext(ctx,
			`SELECT rpm, tpm, concurrency, monthly_token_quota FROM quotas WHERE project_id = $1`,
			projectID,
		).Scan(&q.RPM, &q.TPM, &q.Concurrency, &q.MonthlyTokenQuota)
		if err == sql.ErrNoRows {
			return ratelimit.DefaultQuota(), nil
		}
		if err != nil {
			return ratelimit.Quota{}, err
		}
		return q, nil
	})
}

// T-QL-08: lowering a quota does not interrupt in-flight requests (their
// leases stay valid and their release reconciles normally); it only rejects
// subsequent new requests (the gateway reads the new quota from its refreshed
// catalog snapshot).
func TestDecreaseQuota_DoesNotInterruptInFlightOnlyRejectsNew(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	rds := sharedRDS(t)
	ctx := context.Background()

	pid := "prj_decrease_" + newProjectID(t)
	seedProject(t, db, pid, &ratelimit.Quota{RPM: 100, TPM: 100000, Concurrency: 5, MonthlyTokenQuota: 100000})
	cleanupProject(t, rds, pid)

	l := ratelimit.New(rds, dbQuotaSource(t, db), ratelimit.Config{})

	// Two in-flight requests under the original concurrency limit of 5.
	inFlight := make([]*ratelimit.Lease, 0, 2)
	for i := 0; i < 2; i++ {
		res := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 100})
		if !res.Allowed {
			t.Fatalf("in-flight acquire %d rejected: %s", i, res.Dimension)
		}
		inFlight = append(inFlight, res.Lease)
	}

	// Owner lowers concurrency to 1 (below the current in-flight count).
	if _, err := db.Exec(`UPDATE quotas SET concurrency = 1 WHERE project_id = $1`, pid); err != nil {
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
