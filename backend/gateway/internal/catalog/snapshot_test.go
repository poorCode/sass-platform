package catalog_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/gateway/internal/catalog"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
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
	rds := dbtest.Redis(t)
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

// T-PQ-08 / T-PQ-10 (gateway snapshot): each callable model carries its
// pt_multiplier_micro and the price version effective at load time
// (half-open [effective_from, effective_to)); multiplier and price changes
// refresh within 1s of a catalog:version bump.
func TestSnapshot_LoadsPTMultiplierAndCurrentPrice(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	// PostgreSQL timestamptz has microsecond precision; truncate the wall
	// clock so the values read back from the price rows compare Equal to the
	// in-memory instants on hosts whose clock is nanosecond-granular (Linux
	// CI).
	now := time.Now().UTC().Truncate(time.Microsecond)
	rows := []struct {
		id, name, status string
		multiplier       int64
	}{
		{"mdl_pm_a", "alpha", "active", 1_000_000},
		{"mdl_pm_b", "beta", "deprecated", 1_500_000},
		{"mdl_pm_c", "gamma", "active", 0},
		{"mdl_pm_d", "delta", "disabled", 2_000_000},
	}
	for _, r := range rows {
		if _, err := db.Exec(`INSERT INTO models (id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens, status, pt_multiplier_micro, created_at)
			VALUES ($1, $2, 'openai', $3, $4, 128000, 4096, $5, $6, $7)`,
			r.id, r.name, "openai/"+r.name, []string{"text"}, r.status, r.multiplier, now); err != nil {
			t.Fatalf("seed model %s: %v", r.id, err)
		}
	}
	// alpha: past version + current + future version; the current one wins.
	if _, err := db.Exec(`INSERT INTO model_prices (id, model_id, input_price, output_price, cache_read_price, effective_from, effective_to) VALUES
		('mpx_pm_a1', 'mdl_pm_a', 100, 200, NULL, $1, $2),
		('mpx_pm_a2', 'mdl_pm_a', 1000000, 2000000, 250000, $2, $3),
		('mpx_pm_a3', 'mdl_pm_a', 3000000, 4000000, NULL, $3, NULL)`,
		now.Add(-72*time.Hour), now.Add(-time.Hour), now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	// beta: deprecated callable model with a current price.
	if _, err := db.Exec(`INSERT INTO model_prices (id, model_id, input_price, output_price, effective_from) VALUES
		('mpx_pm_b1', 'mdl_pm_b', 500000, 1000000, $1)`, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	// gamma: non-budget model without any price version.
	// delta: disabled model with a price — not callable, still present in the table.

	s := catalog.NewSnapshotter(db)
	if err := s.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	m, appErr := s.Resolve("alpha")
	if appErr != nil {
		t.Fatalf("Resolve(alpha): %v", appErr)
	}
	if m.PTMultiplierMicro != 1_000_000 {
		t.Errorf("alpha PTMultiplierMicro = %d, want 1000000", m.PTMultiplierMicro)
	}
	if m.Price == nil || m.Price.InputPrice != 1000000 || m.Price.OutputPrice != 2000000 {
		t.Fatalf("alpha current price = %+v, want input 1000000 output 2000000", m.Price)
	}
	if m.Price.CacheReadPrice == nil || *m.Price.CacheReadPrice != 250000 {
		t.Errorf("alpha cache_read_price = %v, want 250000", m.Price.CacheReadPrice)
	}
	if !m.Price.EffectiveFrom.Equal(now.Add(-time.Hour)) || m.Price.EffectiveTo == nil || !m.Price.EffectiveTo.Equal(now.Add(time.Hour)) {
		t.Errorf("alpha price interval = [%v, %v)", m.Price.EffectiveFrom, m.Price.EffectiveTo)
	}

	beta, appErr := s.Resolve("beta")
	if appErr != nil {
		t.Fatalf("Resolve(beta): %v", appErr)
	}
	if beta.PTMultiplierMicro != 1_500_000 || beta.Price == nil || beta.Price.InputPrice != 500000 || beta.Price.OutputPrice != 1000000 {
		t.Fatalf("beta = multiplier %d price %+v", beta.PTMultiplierMicro, beta.Price)
	}
	if beta.Price.EffectiveTo != nil {
		t.Errorf("beta open-ended price effective_to = %v, want nil", beta.Price.EffectiveTo)
	}

	gamma, appErr := s.Resolve("gamma")
	if appErr != nil {
		t.Fatalf("Resolve(gamma): %v", appErr)
	}
	if gamma.PTMultiplierMicro != 0 || gamma.Price != nil {
		t.Fatalf("gamma = multiplier %d price %+v, want 0 / nil", gamma.PTMultiplierMicro, gamma.Price)
	}
	if _, appErr := s.Resolve("delta"); appErr == nil || appErr.Code != "model_not_found" {
		t.Fatalf("disabled delta resolved: %v", appErr)
	}

	// A multiplier write + catalog:version bump refreshes the snapshot within 1s.
	rds := dbtest.Redis(t)
	live := catalog.NewSnapshotterWithConfig(db, rds, catalog.Config{
		RefreshInterval:     time.Hour,
		VersionPollInterval: 20 * time.Millisecond,
	})
	if _, err := ratelimit.BumpCatalogVersion(context.Background(), rds); err != nil {
		t.Fatal(err)
	}
	if err := live.Bootstrap(context.Background()); err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	live.Start()
	defer live.Stop()

	if _, err := db.Exec(`UPDATE models SET pt_multiplier_micro = 0 WHERE id = 'mdl_pm_a'`); err != nil {
		t.Fatal(err)
	}
	// Bring the future pricing forward (a2 closes, a3 becomes current) inside
	// one transaction so the deferred exclusion constraint sees the final state.
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`UPDATE model_prices SET effective_to = $1 WHERE id = 'mpx_pm_a2'`, now.Add(-10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`UPDATE model_prices SET effective_from = $1 WHERE id = 'mpx_pm_a3'`, now.Add(-10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if _, err := ratelimit.BumpCatalogVersion(context.Background(), rds); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		m2, appErr := live.Resolve("alpha")
		if appErr == nil && m2.PTMultiplierMicro == 0 && m2.Price != nil && m2.Price.InputPrice == 3000000 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("snapshot did not refresh multiplier/price within 1s of catalog:version bump")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// M10 (ADR-0012 / testing-strategy §2.3): the current price version is
// selected with the injected snapshot clock, not time.Now, so a price
// boundary can be exercised deterministically with a fake clock.
func TestSnapshot_UsesInjectedClockForCurrentPrice(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	boundary := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	if _, err := db.Exec(`INSERT INTO models (id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens, status, pt_multiplier_micro, created_at)
		VALUES ('mdl_clk', 'clock-x', 'openai', 'openai/clock-x', $1, 128000, 4096, 'active', 1000000, $2)`,
		[]string{"text"}, boundary.Add(-48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO model_prices (id, model_id, input_price, output_price, effective_from, effective_to) VALUES
		('mpx_clk_old', 'mdl_clk', 1000000, 2000000, $1, $2),
		('mpx_clk_new', 'mdl_clk', 5000000, 6000000, $2, NULL)`,
		boundary.Add(-24*time.Hour), boundary); err != nil {
		t.Fatal(err)
	}
	fake := clock.NewFake(boundary.Add(-time.Second))
	s := catalog.NewSnapshotterWithConfig(db, nil, catalog.Config{
		RefreshInterval:     time.Hour,
		VersionPollInterval: time.Hour,
		Clock:               fake,
	})
	if err := s.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh before boundary: %v", err)
	}
	m, appErr := s.Resolve("clock-x")
	if appErr != nil || m.Price == nil || m.Price.InputPrice != 1000000 || m.Price.OutputPrice != 2000000 {
		t.Fatalf("before boundary price = %+v err=%v, want old 1000000/2000000", m.Price, appErr)
	}
	// Move the fake clock to the boundary (effective_to is exclusive): the new
	// version becomes current on the next refresh.
	fake.Advance(time.Second)
	if err := s.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh at boundary: %v", err)
	}
	m, appErr = s.Resolve("clock-x")
	if appErr != nil || m.Price == nil || m.Price.InputPrice != 5000000 || m.Price.OutputPrice != 6000000 {
		t.Fatalf("at boundary price = %+v err=%v, want new 5000000/6000000", m.Price, appErr)
	}
	if !m.Price.EffectiveFrom.Equal(boundary) || m.Price.EffectiveTo != nil {
		t.Fatalf("new price interval = [%v, %v)", m.Price.EffectiveFrom, m.Price.EffectiveTo)
	}
}
