package quota_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/quota"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/partition"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
)

const (
	testOrg  = "org_01QUOTATEST0000000000000001"
	otherOrg = "org_01QUOTATEST0000000000000002"
	projID   = "prj_01QUOTATEST0000000000000001"
	otherPrj = "prj_01QUOTATEST0000000000000002"
)

func TestGetProjectQuota_DefaultAndRowAndPeak(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	now := time.Now().UTC().Truncate(time.Hour)
	// The migration only provisions the current and next month; make sure the
	// 40-day-old bucket has a partition.
	if _, err := partition.EnsureMonth(context.Background(), db, "usage_aggregates", now.AddDate(0, 0, -40)); err != nil {
		t.Fatalf("ensure old partition: %v", err)
	}
	clk := clock.NewFake(now)
	svc := quota.NewService(db, clk)
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO organizations (id, name, status) VALUES ($1, 'A', 'active'), ($2, 'B', 'active')`, []any{testOrg, otherOrg}},
		{`INSERT INTO projects (id, org_id, name, status) VALUES ($1, $3, 'p1', 'active'), ($2, $4, 'p2', 'active')`, []any{projID, otherPrj, testOrg, otherOrg}},
		// Day buckets: two days within 30d, one older than 30d that must be ignored.
		{`INSERT INTO usage_aggregates (granularity, bucket_start, org_id, project_id, api_key_id, model_id, requests, total_tokens) VALUES
			('day', $1, $3, $5, 'key_a', 'mdl_a', 10, 100),
			('day', $1, $3, $5, 'key_b', 'mdl_a', 5, 50),
			('day', $2, $3, $5, 'key_a', 'mdl_a', 40, 400),
			('hour', $1, $3, $5, 'key_a', 'mdl_a', 999, 9999),
			('day', $4, $3, $5, 'key_a', 'mdl_a', 999, 9999)`,
			[]any{now.Add(-24 * time.Hour), now.Add(-2 * time.Hour), testOrg, now.AddDate(0, 0, -40), projID}},
	} {
		if _, err := db.Exec(q.sql, q.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	sess := &auth.Session{UserID: "usr_owner", CurrentOrgID: testOrg}
	if _, err := db.Exec(`INSERT INTO users (user_id, email, password_hash, status) VALUES ('usr_owner', 'o-'||$1||'@example.com', 'x', 'active')`, strings.ToLower(ids.Real("q"))); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ('mem_owner', 'usr_owner', $1, $2, 'active')`, testOrg, rbac.RoleOwner); err != nil {
		t.Fatal(err)
	}

	// No quotas row -> platform defaults.
	q, err := svc.GetProjectQuota(context.Background(), sess, projID)
	if err != nil {
		t.Fatal(err)
	}
	if q.RPM != 600 || q.TPM != 200000 || q.Concurrency != 50 || q.MonthlyTokenQuota != 10000000 {
		t.Fatalf("default quota = %+v", q)
	}
	// Peak = max daily total across keys: 40 requests / 400 tokens (hour + stale ignored).
	if q.Peak30dRequests != 40 || q.Peak30dTokens != 400 {
		t.Fatalf("peak = %d/%d, want 40/400", q.Peak30dRequests, q.Peak30dTokens)
	}

	// With a quotas row -> row values win.
	if _, err := db.Exec(`INSERT INTO quotas (org_id, project_id, rpm, tpm, concurrency, monthly_token_quota) VALUES ($1, $2, 10, 20, 3, 40)`, testOrg, projID); err != nil {
		t.Fatal(err)
	}
	q, err = svc.GetProjectQuota(context.Background(), sess, projID)
	if err != nil {
		t.Fatal(err)
	}
	if q.RPM != 10 || q.TPM != 20 || q.Concurrency != 3 || q.MonthlyTokenQuota != 40 {
		t.Fatalf("stored quota = %+v", q)
	}

	// Cross-org project -> 404 not_found.
	_, err = svc.GetProjectQuota(context.Background(), sess, otherPrj)
	var aerr *apperror.Error
	if !errors.As(err, &aerr) || aerr.Code != "not_found" || aerr.Status != 404 {
		t.Fatalf("cross-org err = %v, want not_found", err)
	}

	// Viewer may read (Read permission).
	if _, err := db.Exec(`UPDATE memberships SET role = 'viewer' WHERE mem_id = 'mem_owner'`); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GetProjectQuota(context.Background(), sess, projID); err != nil {
		t.Fatalf("viewer read failed: %v", err)
	}
	// Removed membership -> 403 forbidden.
	if _, err := db.Exec(`UPDATE memberships SET status = 'removed' WHERE mem_id = 'mem_owner'`); err != nil {
		t.Fatal(err)
	}
	_, err = svc.GetProjectQuota(context.Background(), sess, projID)
	if !errors.As(err, &aerr) || aerr.Code != "forbidden" {
		t.Fatalf("removed membership err = %v, want forbidden", err)
	}
}
