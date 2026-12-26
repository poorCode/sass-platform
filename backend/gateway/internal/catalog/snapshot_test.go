package catalog_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/gateway/internal/catalog"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

func seedModels(t *testing.T, db *sql.DB) {
	t.Helper()
	rows := []struct {
		id, name, provider, routerID, status string
		created                              time.Time
	}{
		{"mdl_active", "gpt-x", "openai", "openai/gpt-x", "active", time.Unix(1730000000, 0).UTC()},
		{"mdl_dep", "embed-x", "internal", "internal/embed-x", "deprecated", time.Unix(1730000001, 0).UTC()},
		{"mdl_disabled", "off-x", "openai", "openai/off-x", "disabled", time.Unix(1730000002, 0).UTC()},
		{"mdl_retired", "old-x", "openai", "openai/old-x", "retired", time.Unix(1730000003, 0).UTC()},
	}
	for _, r := range rows {
		if _, err := db.Exec(`INSERT INTO models (id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens, status, created_at)
			VALUES ($1, $2, $3, $4, $5, 128000, 4096, $6, $7)`,
			r.id, r.name, r.provider, r.routerID, []string{"text"}, r.status, r.created); err != nil {
			t.Fatalf("seed model %s: %v", r.id, err)
		}
	}
}

// T-CAT-01 / T-GW-01: Resolve returns callable models (active, deprecated) and
// 404 model_not_found for disabled/retired/unknown; no snapshot → 503.
func TestSnapshot_Resolve(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	seedModels(t, db)
	s := catalog.NewSnapshotter(db)

	// Before Refresh the snapshot is empty: service_unavailable (503).
	if _, appErr := s.Resolve("gpt-x"); appErr == nil || appErr.Status != 503 || appErr.Code != "service_unavailable" {
		t.Fatalf("empty snapshot error = %v, want 503 service_unavailable", appErr)
	}

	if err := s.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if !s.Loaded() {
		t.Fatal("Loaded() = false after Refresh")
	}
	m, appErr := s.Resolve("gpt-x")
	if appErr != nil {
		t.Fatalf("Resolve(gpt-x): %v", appErr)
	}
	if m.ID != "mdl_active" || m.RouterModelID != "openai/gpt-x" || m.MaxOutputTokens != 4096 || m.ContextWindow != 128000 {
		t.Fatalf("resolved model = %+v", m)
	}
	if _, appErr := s.Resolve("embed-x"); appErr != nil {
		t.Fatalf("deprecated model must resolve: %v", appErr)
	}
	for _, name := range []string{"off-x", "old-x", "unknown"} {
		if _, appErr := s.Resolve(name); appErr == nil || appErr.Status != 404 || appErr.Code != "model_not_found" {
			t.Fatalf("Resolve(%q) = %v, want 404 model_not_found", name, appErr)
		}
	}
}

// T-CAT-01: List returns only active+deprecated models, ordered by model_name
// with desc default semantics at the caller, and cursor pagination.
func TestSnapshot_ListPagination(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	seedModels(t, db)
	s := catalog.NewSnapshotter(db)
	if err := s.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}

	// Ascending: embed-x, gpt-x (disabled/retired excluded).
	page, appErr := s.List(catalog.ListParams{Limit: 10, Desc: false})
	if appErr != nil {
		t.Fatal(appErr)
	}
	if len(page.Items) != 2 || page.Items[0].ModelName != "embed-x" || page.Items[1].ModelName != "gpt-x" || page.HasMore {
		t.Fatalf("asc page = %+v", page)
	}

	// Descending with limit 1: first page gpt-x, has_more true; after gpt-x
	// gives embed-x, has_more false.
	page, appErr = s.List(catalog.ListParams{Limit: 1, Desc: true})
	if appErr != nil {
		t.Fatal(appErr)
	}
	if len(page.Items) != 1 || page.Items[0].ModelName != "gpt-x" || !page.HasMore {
		t.Fatalf("desc first page = %+v", page)
	}
	page, appErr = s.List(catalog.ListParams{Limit: 1, Desc: true, After: "gpt-x"})
	if appErr != nil {
		t.Fatal(appErr)
	}
	if len(page.Items) != 1 || page.Items[0].ModelName != "embed-x" || page.HasMore {
		t.Fatalf("desc second page = %+v", page)
	}
	page, appErr = s.List(catalog.ListParams{Limit: 10, Desc: true, After: "embed-x"})
	if appErr != nil {
		t.Fatal(appErr)
	}
	if len(page.Items) != 0 || page.HasMore || page.Items == nil {
		t.Fatalf("after last = %+v", page)
	}

	// Cursor not in the list: position-based continuation.
	page, appErr = s.List(catalog.ListParams{Limit: 10, Desc: false, After: "a-unknown"})
	if appErr != nil {
		t.Fatal(appErr)
	}
	if len(page.Items) != 2 || page.Items[0].ModelName != "embed-x" {
		t.Fatalf("after unknown asc = %+v", page)
	}
}

// Refresh failure keeps the previous snapshot.
func TestSnapshot_RefreshFailureKeepsPrevious(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	seedModels(t, db)
	s := catalog.NewSnapshotter(db)
	if err := s.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	if err := s.Refresh(context.Background()); err == nil {
		t.Fatal("Refresh on closed DB returned nil error")
	}
	if _, appErr := s.Resolve("gpt-x"); appErr != nil {
		t.Fatalf("previous snapshot lost: %v", appErr)
	}
	if m, ok := s.ModelByID("mdl_active"); !ok || m.ModelName != "gpt-x" {
		t.Fatalf("ModelByID = %+v, %v", m, ok)
	}
}

// T-GW-12: catalog:version is compared every VersionPollInterval; a bump
// refreshes the snapshot within the poll interval (new model visible, new
// status applied) and quota rows/default quota are part of the same snapshot.
func TestSnapshot_HotReloadOnVersionBump(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	seedModels(t, db)
	rds := redis.MustNewRedis(redis.RedisConf{Host: dbtest.RedisAddr(), Type: "node"})
	ctx := context.Background()

	s := catalog.NewSnapshotterWithConfig(db, rds, catalog.Config{
		RefreshInterval:     time.Hour,
		VersionPollInterval: 20 * time.Millisecond,
		DefaultQuota:        ratelimit.Quota{RPM: 111, TPM: 222, Concurrency: 3, MonthlyTokenQuota: 444},
	})
	if _, err := ratelimit.BumpCatalogVersion(ctx, rds); err != nil {
		t.Fatalf("bump: %v", err)
	}
	if err := s.Bootstrap(ctx); err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	s.Start()
	defer s.Stop()

	if _, appErr := s.Resolve("gpt-new"); appErr == nil {
		t.Fatal("gpt-new resolved before it exists")
	}
	// Default quota for a project without a row comes from the snapshot.
	if q, err := s.Quota(ctx, "prj_none"); err != nil || q.RPM != 111 || q.TPM != 222 || q.Concurrency != 3 || q.MonthlyTokenQuota != 444 {
		t.Fatalf("default quota = %+v err = %v", q, err)
	}

	// Insert a new model, a per-project quota, disable gpt-x, bump version.
	if _, err := db.Exec(`INSERT INTO models (id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens, status, created_at)
		VALUES ('mdl_new', 'gpt-new', 'openai', 'openai/gpt-new', $1, 8192, 1024, 'active', $2)`,
		[]string{"text"}, time.Unix(1730000010, 0).UTC()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE models SET status = 'disabled' WHERE model_name = 'gpt-x'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO organizations (id, name, status) VALUES ('org_q', 'Q', 'active')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO projects (id, org_id, name, status) VALUES ('prj_q', 'org_q', 'P', 'active')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO quotas (org_id, project_id, rpm, tpm, concurrency, monthly_token_quota)
		VALUES ('org_q', 'prj_q', 5, 1000, 2, 5000)`); err != nil {
		t.Fatal(err)
	}
	if _, err := ratelimit.BumpCatalogVersion(ctx, rds); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, appErr := s.Resolve("gpt-new"); appErr == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("snapshot did not refresh within 1s of catalog:version bump")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, appErr := s.Resolve("gpt-x"); appErr == nil || appErr.Code != "model_not_found" {
		t.Fatalf("gpt-x should be disabled after refresh, err = %v", appErr)
	}
	if q, err := s.Quota(ctx, "prj_q"); err != nil || q.RPM != 5 || q.TPM != 1000 || q.Concurrency != 2 || q.MonthlyTokenQuota != 5000 {
		t.Fatalf("project quota = %+v err = %v", q, err)
	}
}

// T-GW-12: the periodic full refresh (30s default) refreshes even without a
// version bump; a failed refresh keeps the last good snapshot.
func TestSnapshot_PeriodicRefreshAndFailureKeepsCache(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	seedModels(t, db)
	ctx := context.Background()
	s := catalog.NewSnapshotterWithConfig(db, nil, catalog.Config{
		RefreshInterval:     30 * time.Millisecond,
		VersionPollInterval: time.Hour,
	})
	if err := s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	s.Start()
	defer s.Stop()

	if _, err := db.Exec(`INSERT INTO models (id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens, status, created_at)
		VALUES ('mdl_poll', 'gpt-poll', 'openai', 'openai/gpt-poll', $1, 8192, 1024, 'active', $2)`,
		[]string{"text"}, time.Unix(1730000020, 0).UTC()); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, appErr := s.Resolve("gpt-poll"); appErr == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("periodic refresh did not pick up the new model")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Close PG: the poller keeps failing but the snapshot stays usable.
	_ = db.Close()
	time.Sleep(100 * time.Millisecond)
	if _, appErr := s.Resolve("gpt-poll"); appErr != nil {
		t.Fatalf("last good snapshot lost after PG failure: %v", appErr)
	}

	// No snapshot at all → Quota returns ErrNoSnapshot (limiter → 503).
	empty := catalog.NewSnapshotterWithConfig(db, nil, catalog.Config{})
	if _, err := empty.Quota(ctx, "prj_x"); err == nil {
		t.Fatal("Quota on empty snapshot returned nil error")
	}
}

// Review A3: monthly_token_quota = 0 is a valid quotas value (CHECK >= 0)
// meaning "no monthly tokens": the snapshot must keep 0 instead of replacing
// it with the platform default, while negative values still fall back.
func TestSnapshot_ZeroMonthlyQuotaIsPreserved(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	seedModels(t, db)
	ctx := context.Background()
	s := catalog.NewSnapshotterWithConfig(db, nil, catalog.Config{
		RefreshInterval:     time.Hour,
		VersionPollInterval: time.Hour,
		DefaultQuota:        ratelimit.Quota{RPM: 111, TPM: 222, Concurrency: 3, MonthlyTokenQuota: 444},
	})
	if _, err := db.Exec(`INSERT INTO organizations (id, name, status) VALUES ('org_z', 'Z', 'active')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO projects (id, org_id, name, status) VALUES ('prj_z', 'org_z', 'Z', 'active')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO quotas (org_id, project_id, rpm, tpm, concurrency, monthly_token_quota)
		VALUES ('org_z', 'prj_z', 5, 1000, 2, 0)`); err != nil {
		t.Fatal(err)
	}
	if err := s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	q, err := s.Quota(ctx, "prj_z")
	if err != nil {
		t.Fatal(err)
	}
	if q.MonthlyTokenQuota != 0 {
		t.Fatalf("MonthlyTokenQuota = %d, want 0 (must not be replaced by default %d)", q.MonthlyTokenQuota, 444)
	}
	if q.RPM != 5 || q.TPM != 1000 || q.Concurrency != 2 {
		t.Fatalf("other dimensions = %+v", q)
	}
	// A project without a quotas row still inherits the default quota.
	if q, err := s.Quota(ctx, "prj_none"); err != nil || q.MonthlyTokenQuota != 444 {
		t.Fatalf("default quota = %+v err = %v", q, err)
	}
}
