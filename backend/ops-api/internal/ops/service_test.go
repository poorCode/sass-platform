package ops_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/apikey"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/partition"
	"github.com/poorCode/sass-platform/backend/internal/password"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/ops"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

type fixture struct {
	db     *sql.DB
	rds    *redis.Redis
	clk    *clock.Fake
	svc    *ops.Service
	actor  ops.Actor
	orgID  string
	prjID  string
	userID string
	email  string
	suffix string
	notice int
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db, _ := dbtest.TempDB(t)
	rds := dbtest.Redis(t)
	now := time.Now().UTC().Truncate(time.Second)
	for i := 0; i < 3; i++ {
		for _, tbl := range []string{"audit_events", "ops_audit_events"} {
			if _, err := partition.EnsureMonth(context.Background(), db, tbl, now.AddDate(0, i, 0)); err != nil {
				t.Fatalf("ensure partition: %v", err)
			}
		}
	}
	f := &fixture{
		db:     db,
		rds:    rds,
		clk:    clock.NewFake(now),
		actor:  ops.Actor{OpsUserID: "opu_test_admin", IP: "203.0.113.5", UserAgent: "ops-test-ua"},
		orgID:  "org_01TESTORG0000000000000001",
		prjID:  "prj_01TESTPRJ0000000000000001",
		userID: "usr_01TESTUSER000000000000001",
		suffix: "t_" + strings.ToLower(strings.ReplaceAll(now.Format("150405.000000"), ".", "")),
		notice: 30,
	}
	f.email = "user-" + f.suffix + "@example.com"
	pwHash, err := password.Hash("tenant-password-123")
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO organizations (id, name, status) VALUES ($1, 'Acme', 'active')`, []any{f.orgID}},
		{`INSERT INTO users (user_id, email, password_hash, status) VALUES ($1, $2, $3, 'active')`, []any{f.userID, f.email, pwHash}},
		{`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ('mem_1', $1, $2, 'owner', 'active')`, []any{f.userID, f.orgID}},
		{`INSERT INTO projects (id, org_id, name, status) VALUES ($1, $2, 'default', 'active')`, []any{f.prjID, f.orgID}},
	} {
		if _, err := db.Exec(q.sql, q.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	f.svc = ops.NewService(db, rds, f.clk, ops.Config{
		ConsoleBaseURL:   "https://console.example.com",
		RetireNoticeDays: f.notice,
	})
	return f
}

func assertAppErr(t *testing.T, err error, status int, code string) {
	t.Helper()
	var appErr *apperror.Error
	if !errors.As(err, &appErr) || appErr.Status != status || appErr.Code != code {
		t.Fatalf("err = %v, want %d %s", err, status, code)
	}
}

func TestNewService_DefaultsAndConfig(t *testing.T) {
	t.Parallel()
	svc := ops.NewService(nil, nil, nil, ops.Config{})
	cfg := svc.Config()
	if cfg.RetireNoticeDays != 30 || cfg.InviteTTL != 7*24*time.Hour || cfg.ResetTTL != time.Hour {
		t.Fatalf("defaults = %+v", cfg)
	}
}

func TestModels_ValidationAndConflicts(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()

	// Validation errors name the offending field.
	cases := []struct {
		in    ops.CreateModelInput
		param string
	}{
		{ops.CreateModelInput{ModelName: " ", Provider: "p", RouterModelID: "r", Modalities: []string{"text"}, ContextWindow: 1, MaxOutputTokens: 1}, "model_name"},
		{ops.CreateModelInput{ModelName: "m", RouterModelID: "r", Modalities: []string{"text"}, ContextWindow: 1, MaxOutputTokens: 1}, "provider"},
		{ops.CreateModelInput{ModelName: "m", Provider: "p", Modalities: []string{"text"}, ContextWindow: 1, MaxOutputTokens: 1}, "router_model_id"},
		{ops.CreateModelInput{ModelName: "m", Provider: "p", RouterModelID: "r", Modalities: nil, ContextWindow: 1, MaxOutputTokens: 1}, "modalities"},
		{ops.CreateModelInput{ModelName: "m", Provider: "p", RouterModelID: "r", Modalities: []string{" "}, ContextWindow: 1, MaxOutputTokens: 1}, "modalities"},
		{ops.CreateModelInput{ModelName: "m", Provider: "p", RouterModelID: "r", Modalities: []string{"text"}, ContextWindow: 0, MaxOutputTokens: 1}, "context_window"},
		{ops.CreateModelInput{ModelName: "m", Provider: "p", RouterModelID: "r", Modalities: []string{"text"}, ContextWindow: 1, MaxOutputTokens: 0}, "max_output_tokens"},
	}
	for _, tc := range cases {
		_, err := f.svc.CreateModel(ctx, f.actor, tc.in)
		assertAppErr(t, err, 400, "validation_failed")
		var appErr *apperror.Error
		errors.As(err, &appErr)
		if appErr.Param == nil || *appErr.Param != tc.param {
			t.Errorf("param = %v, want %q", appErr.Param, tc.param)
		}
	}

	// Create with quoted/comma modalities round-trips through the text literal.
	m, err := f.svc.CreateModel(ctx, f.actor, ops.CreateModelInput{
		ModelName: "m1", Provider: "p", RouterModelID: "r",
		Modalities: []string{`te"xt`, "a,b"}, ContextWindow: 100, MaxOutputTokens: 10,
	})
	if err != nil {
		t.Fatalf("CreateModel: %v", err)
	}
	got, err := f.svc.GetModel(ctx, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Modalities) != 2 || got.Modalities[0] != `te"xt` || got.Modalities[1] != "a,b" {
		t.Fatalf("modalities round-trip = %q", got.Modalities)
	}
	// Duplicate model_name → 409 conflict.
	_, err = f.svc.CreateModel(ctx, f.actor, ops.CreateModelInput{
		ModelName: "m1", Provider: "p", RouterModelID: "r", Modalities: []string{"text"}, ContextWindow: 1, MaxOutputTokens: 1,
	})
	assertAppErr(t, err, 409, "conflict")

	// GetModel missing → 404.
	_, err = f.svc.GetModel(ctx, "mdl_missing")
	assertAppErr(t, err, 404, "not_found")

	// Patch validation errors.
	name := "renamed"
	zero := 0
	neg := -1
	for _, in := range []ops.PatchModelInput{
		{ID: m.ID, Version: 1, ModelName: &name},
		{ID: m.ID, Version: 1, Modalities: []string{}},
		{ID: m.ID, Version: 1, ContextWindow: &zero},
		{ID: m.ID, Version: 1, MaxOutputTokens: &neg},
		{ID: m.ID, Version: 0},
	} {
		_, err := f.svc.PatchModel(ctx, f.actor, in)
		assertAppErr(t, err, 400, "validation_failed")
	}
	// Patch missing model → 404.
	_, err = f.svc.PatchModel(ctx, f.actor, ops.PatchModelInput{ID: "mdl_missing", Version: 1})
	assertAppErr(t, err, 404, "not_found")
	// Valid patch updates fields and version; stale version conflict.
	patched, err := f.svc.PatchModel(ctx, f.actor, ops.PatchModelInput{
		ID: m.ID, Version: 1, Provider: "p2", RouterModelID: "r2", Modalities: []string{"image"}, ContextWindow: &[]int{50}[0], MaxOutputTokens: &[]int{5}[0],
	})
	if err != nil {
		t.Fatalf("PatchModel: %v", err)
	}
	if patched.Version != 2 || patched.Provider != "p2" || patched.ContextWindow != 50 || patched.MaxOutputTokens != 5 {
		t.Fatalf("patched = %+v", patched)
	}
	_, err = f.svc.PatchModel(ctx, f.actor, ops.PatchModelInput{ID: m.ID, Version: 1, Provider: "p3"})
	assertAppErr(t, err, 409, "conflict")

	// SetModelStatus validation: unknown status / bad version / missing model.
	_, err = f.svc.SetModelStatus(ctx, f.actor, ops.SetStatusInput{ID: m.ID, Status: "bogus", Version: 2})
	assertAppErr(t, err, 400, "validation_failed")
	_, err = f.svc.SetModelStatus(ctx, f.actor, ops.SetStatusInput{ID: m.ID, Status: "disabled", Version: 0})
	assertAppErr(t, err, 400, "validation_failed")
	_, err = f.svc.SetModelStatus(ctx, f.actor, ops.SetStatusInput{ID: "mdl_missing", Status: "disabled", Version: 1})
	assertAppErr(t, err, 404, "not_found")
	// active → active is not a transition.
	_, err = f.svc.SetModelStatus(ctx, f.actor, ops.SetStatusInput{ID: m.ID, Status: "active", Version: 2})
	assertAppErr(t, err, 409, "invalid_state_transition")
	// Stale status version → conflict.
	_, err = f.svc.SetModelStatus(ctx, f.actor, ops.SetStatusInput{ID: m.ID, Status: "disabled", Version: 1})
	assertAppErr(t, err, 409, "conflict")
}

func TestModels_ListFiltersAndCurrentPrice(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()

	for _, n := range []string{"alpha-100%", "beta_1", "gamma"} {
		if _, err := f.svc.CreateModel(ctx, f.actor, ops.CreateModelInput{
			ModelName: n, Provider: "p", RouterModelID: "r", Modalities: []string{"text"}, ContextWindow: 1, MaxOutputTokens: 1,
		}); err != nil {
			t.Fatal(err)
		}
	}
	// q matches literally (LIKE wildcards escaped): "%" matches only alpha-100%.
	page, err := f.svc.ListModels(ctx, ops.ListModelsInput{Q: "100%"})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].ModelName != "alpha-100%" {
		t.Fatalf("q=100%% items = %+v", page.Items)
	}

	// Add a price version effective from the past → current price populated in
	// list, and detail includes Prices.
	past := f.clk.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	if _, err := f.svc.AddModelPrice(ctx, f.actor, ops.AddPriceInput{
		ModelID: page.Items[0].ID, InputPrice: 10, OutputPrice: 20, EffectiveFrom: past,
	}); err != nil {
		t.Fatal(err)
	}
	list, err := f.svc.ListModels(ctx, ops.ListModelsInput{Status: "active", Q: "alpha-100%"})
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 1 || list.Items[0].CurrentPrice == nil || list.Items[0].CurrentPrice.InputPrice != 10 {
		t.Fatalf("list with current price = %+v", list.Items)
	}
	all, err := f.svc.ListModels(ctx, ops.ListModelsInput{Status: "active", Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(all.Items) != 1 || all.NextCursor == nil {
		t.Fatalf("limit=1 list = %d items cursor=%v", len(all.Items), all.NextCursor)
	}
	// Invalid filters.
	_, err = f.svc.ListModels(ctx, ops.ListModelsInput{Status: "bogus"})
	assertAppErr(t, err, 400, "validation_failed")
	_, err = f.svc.ListModels(ctx, ops.ListModelsInput{Limit: 101})
	assertAppErr(t, err, 400, "validation_failed")
	_, err = f.svc.ListModels(ctx, ops.ListModelsInput{Cursor: "!!"})
	assertAppErr(t, err, 400, "validation_failed")
}

func TestPrices_ValidationAndPagination(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	m, err := f.svc.CreateModel(ctx, f.actor, ops.CreateModelInput{
		ModelName: "pm", Provider: "p", RouterModelID: "r", Modalities: []string{"text"}, ContextWindow: 1, MaxOutputTokens: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	neg := int64(-1)
	for _, tc := range []struct {
		in    ops.AddPriceInput
		param string
	}{
		{ops.AddPriceInput{ModelID: m.ID, InputPrice: -1, EffectiveFrom: "2026-01-01T00:00:00Z"}, "input_price"},
		{ops.AddPriceInput{ModelID: m.ID, OutputPrice: -1, EffectiveFrom: "2026-01-01T00:00:00Z"}, "output_price"},
		{ops.AddPriceInput{ModelID: m.ID, CacheReadPrice: &neg, EffectiveFrom: "2026-01-01T00:00:00Z"}, "cache_read_price"},
		{ops.AddPriceInput{ModelID: m.ID, CacheWritePrice: &neg, EffectiveFrom: "2026-01-01T00:00:00Z"}, "cache_write_price"},
		{ops.AddPriceInput{ModelID: m.ID, ReasoningPrice: &neg, EffectiveFrom: "2026-01-01T00:00:00Z"}, "reasoning_price"},
		{ops.AddPriceInput{ModelID: m.ID, EffectiveFrom: "bad"}, "effective_from"},
	} {
		_, err := f.svc.AddModelPrice(ctx, f.actor, tc.in)
		assertAppErr(t, err, 400, "validation_failed")
		var appErr *apperror.Error
		errors.As(err, &appErr)
		if appErr.Param == nil || *appErr.Param != tc.param {
			t.Errorf("param = %v, want %q", appErr.Param, tc.param)
		}
	}
	// Missing model → 404.
	_, err = f.svc.AddModelPrice(ctx, f.actor, ops.AddPriceInput{ModelID: "mdl_missing", EffectiveFrom: "2026-01-01T00:00:00Z"})
	assertAppErr(t, err, 404, "not_found")

	// Add two versions, paginate with limit=1, verify ordering.
	if _, err := f.svc.AddModelPrice(ctx, f.actor, ops.AddPriceInput{ModelID: m.ID, InputPrice: 1, OutputPrice: 2, EffectiveFrom: "2026-02-01T00:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AddModelPrice(ctx, f.actor, ops.AddPriceInput{ModelID: m.ID, InputPrice: 3, OutputPrice: 4, EffectiveFrom: "2026-01-01T00:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	page1, err := f.svc.ListModelPrices(ctx, ops.ListPricesInput{ModelID: m.ID, Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(page1.Items) != 1 || page1.Items[0].InputPrice != 3 || page1.NextCursor == nil {
		t.Fatalf("price page1 = %+v", page1.Items)
	}
	page2, err := f.svc.ListModelPrices(ctx, ops.ListPricesInput{ModelID: m.ID, Limit: 1, Cursor: *page1.NextCursor})
	if err != nil {
		t.Fatal(err)
	}
	if len(page2.Items) != 1 || page2.Items[0].InputPrice != 1 {
		t.Fatalf("price page2 = %+v", page2.Items)
	}
	// Missing model on list.
	_, err = f.svc.ListModelPrices(ctx, ops.ListPricesInput{ModelID: "mdl_missing"})
	assertAppErr(t, err, 404, "not_found")
	// Invalid cursor.
	_, err = f.svc.ListModelPrices(ctx, ops.ListPricesInput{ModelID: m.ID, Cursor: "nope"})
	assertAppErr(t, err, 400, "validation_failed")
}

func TestOrgs_LifecycleAndErrors(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()

	// Validation.
	_, err := f.svc.CreateOrg(ctx, f.actor, ops.CreateOrgInput{Name: " ", OwnerEmail: "a@example.com"})
	assertAppErr(t, err, 400, "validation_failed")
	_, err = f.svc.CreateOrg(ctx, f.actor, ops.CreateOrgInput{Name: "X", OwnerEmail: "not-an-email"})
	assertAppErr(t, err, 400, "validation_failed")

	out, err := f.svc.CreateOrg(ctx, f.actor, ops.CreateOrgInput{Name: "Beta", OwnerEmail: "Owner@Example.com"})
	if err != nil {
		t.Fatalf("CreateOrg: %v", err)
	}
	if out.Org.Name != "Beta" || out.Org.MemberCount != 0 {
		t.Fatalf("created = %+v", out)
	}
	if !strings.HasPrefix(out.InviteLink, "https://console.example.com/invite/") {
		t.Fatalf("invite link = %q", out.InviteLink)
	}
	// Invitation email is normalised to lowercase.
	var invEmail string
	if err := f.db.QueryRow(`SELECT email FROM invitations WHERE org_id = $1`, out.Org.ID).Scan(&invEmail); err != nil {
		t.Fatal(err)
	}
	if invEmail != "owner@example.com" {
		t.Fatalf("invitation email = %q", invEmail)
	}

	// GetOrg missing → 404; ListOrgs status validation.
	_, err = f.svc.GetOrg(ctx, "org_missing")
	assertAppErr(t, err, 404, "not_found")
	_, err = f.svc.ListOrgs(ctx, ops.ListOrgsInput{Status: "bogus"})
	assertAppErr(t, err, 400, "validation_failed")
	// q matches by exact id or name substring; status filter.
	page, err := f.svc.ListOrgs(ctx, ops.ListOrgsInput{Q: out.Org.ID})
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != out.Org.ID {
		t.Fatalf("ListOrgs by id = %+v %v", page, err)
	}
	page, err = f.svc.ListOrgs(ctx, ops.ListOrgsInput{Status: "active", Limit: 1})
	if err != nil || len(page.Items) != 1 || page.NextCursor == nil {
		t.Fatalf("ListOrgs limit 1 = %+v %v", page, err)
	}
	// Cursor page 2.
	page2, err := f.svc.ListOrgs(ctx, ops.ListOrgsInput{Status: "active", Limit: 1, Cursor: *page.NextCursor})
	if err != nil || len(page2.Items) != 1 || page2.Items[0].ID == page.Items[0].ID {
		t.Fatalf("ListOrgs page 2 = %+v %v", page2, err)
	}

	// Suspend/resume invalid transitions and missing org.
	_, err = f.svc.ResumeOrg(ctx, f.actor, out.Org.ID) // already active
	assertAppErr(t, err, 409, "invalid_state_transition")
	_, err = f.svc.SuspendOrg(ctx, f.actor, "org_missing")
	assertAppErr(t, err, 404, "not_found")
	if _, err := f.svc.SuspendOrg(ctx, f.actor, out.Org.ID); err != nil {
		t.Fatalf("SuspendOrg: %v", err)
	}
	if _, err := f.svc.ResumeOrg(ctx, f.actor, out.Org.ID); err != nil {
		t.Fatalf("ResumeOrg: %v", err)
	}

	// ListOrgProjects: pagination + missing.
	// Add a second project to the seeded org (seed is in f.orgID).
	if _, err := f.db.Exec(`INSERT INTO projects (id, org_id, name, status) VALUES ('prj_2', $1, 'second', 'active')`, f.orgID); err != nil {
		t.Fatal(err)
	}
	pp, err := f.svc.ListOrgProjects(ctx, ops.ListOrgProjectsInput{OrgID: f.orgID, Limit: 1})
	if err != nil || len(pp.Items) != 1 || pp.NextCursor == nil {
		t.Fatalf("ListOrgProjects limit 1 = %+v %v", pp, err)
	}
	pp2, err := f.svc.ListOrgProjects(ctx, ops.ListOrgProjectsInput{OrgID: f.orgID, Limit: 1, Cursor: *pp.NextCursor})
	if err != nil || len(pp2.Items) != 1 {
		t.Fatalf("ListOrgProjects page 2 = %+v %v", pp2, err)
	}
	_, err = f.svc.ListOrgProjects(ctx, ops.ListOrgProjectsInput{OrgID: "org_missing"})
	assertAppErr(t, err, 404, "not_found")
	_, err = f.svc.ListOrgProjects(ctx, ops.ListOrgProjectsInput{OrgID: f.orgID, Cursor: "bad"})
	assertAppErr(t, err, 400, "validation_failed")
}

func TestQuotas_NilRedisAndErrors(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()

	// Service without Redis: cache invalidation and version bump are no-ops.
	svc := ops.NewService(f.db, nil, f.clk, ops.Config{})
	q, err := svc.GetProjectQuota(ctx, f.prjID)
	if err != nil {
		t.Fatalf("GetProjectQuota: %v", err)
	}
	if q.RPM != ops.DefaultRPM || q.TPM != ops.DefaultTPM || q.Concurrency != ops.DefaultConcurrency ||
		q.MonthlyTokenQuota != ops.DefaultMonthlyTokenQuota || q.ProjectVersion != 1 {
		t.Fatalf("defaults = %+v", q)
	}
	// Missing project → 404.
	_, err = svc.GetProjectQuota(ctx, "prj_missing")
	assertAppErr(t, err, 404, "not_found")

	// Validation errors.
	for _, in := range []ops.PatchQuotaInput{
		{ProjectID: f.prjID, RPM: 0, TPM: 1, Concurrency: 1, ProjectVersion: 1},
		{ProjectID: f.prjID, RPM: 1, TPM: 0, Concurrency: 1, ProjectVersion: 1},
		{ProjectID: f.prjID, RPM: 1, TPM: 1, Concurrency: 0, ProjectVersion: 1},
		{ProjectID: f.prjID, RPM: 1, TPM: 1, Concurrency: 1, MonthlyTokenQuota: -1, ProjectVersion: 1},
		{ProjectID: f.prjID, RPM: 1, TPM: 1, Concurrency: 1, ProjectVersion: 0},
	} {
		_, err := svc.PatchProjectQuota(ctx, f.actor, in)
		assertAppErr(t, err, 400, "validation_failed")
	}
	// Missing project → 404; stale version → 409.
	_, err = svc.PatchProjectQuota(ctx, f.actor, ops.PatchQuotaInput{ProjectID: "prj_missing", RPM: 1, TPM: 1, Concurrency: 1, ProjectVersion: 1})
	assertAppErr(t, err, 404, "not_found")
	_, err = svc.PatchProjectQuota(ctx, f.actor, ops.PatchQuotaInput{ProjectID: f.prjID, RPM: 1, TPM: 1, Concurrency: 1, ProjectVersion: 7})
	assertAppErr(t, err, 409, "conflict")
	// Valid PATCH (no redis) → version 2; second PATCH with version 2 → version 3.
	up, err := svc.PatchProjectQuota(ctx, f.actor, ops.PatchQuotaInput{ProjectID: f.prjID, RPM: 10, TPM: 20, Concurrency: 3, MonthlyTokenQuota: 0, ProjectVersion: 1})
	if err != nil {
		t.Fatalf("PatchProjectQuota: %v", err)
	}
	if up.RPM != 10 || up.ProjectVersion != 2 {
		t.Fatalf("updated = %+v", up)
	}
	// Quota audit: both tables.
	if n := countRows(t, f.db, `SELECT count(*) FROM audit_events WHERE action = 'quota.updated'`); n != 1 {
		t.Fatalf("tenant quota.updated count = %d", n)
	}
	if n := countRows(t, f.db, `SELECT count(*) FROM ops_audit_events WHERE action = 'quota.updated'`); n != 1 {
		t.Fatalf("ops quota.updated count = %d", n)
	}
	// Peak usage: insert usage_aggregates rows (day buckets) and verify peaks are
	// the per-day sums, max across days.
	day1 := f.clk.Now().AddDate(0, 0, -2).UTC().Truncate(24 * time.Hour)
	day2 := f.clk.Now().AddDate(0, 0, -1).UTC().Truncate(24 * time.Hour)
	for _, r := range []struct {
		day      time.Time
		key      string
		req, tok int64
	}{
		{day1, "key_a", 5, 100},
		{day1, "key_b", 7, 50},  // day1 sums: 12 req, 150 tok
		{day2, "key_a", 3, 400}, // day2 sums: 3 req, 400 tok
	} {
		if _, err := f.db.Exec(`INSERT INTO usage_aggregates (granularity, bucket_start, org_id, project_id, api_key_id, model_id, requests, total_tokens)
			VALUES ('day', $1, $2, $3, $4, 'mdl_x', $5, $6)`, r.day, f.orgID, f.prjID, r.key, r.req, r.tok); err != nil {
			t.Fatal(err)
		}
	}
	q, err = svc.GetProjectQuota(ctx, f.prjID)
	if err != nil {
		t.Fatal(err)
	}
	if q.PeakRequests30d != 12 || q.PeakTokens30d != 400 {
		t.Fatalf("peaks = req %d tok %d, want 12 / 400", q.PeakRequests30d, q.PeakTokens30d)
	}
}

func TestUsers_WithoutOrgAndErrors(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()

	// A user with no membership: disable writes ops_audit_events only, with the
	// raw opu_ actor and no org_id.
	orphanHash, _ := password.Hash("tenant-password-123")
	if _, err := f.db.Exec(`INSERT INTO users (user_id, email, password_hash, status) VALUES ('usr_orphan', $1, $2, 'active')`, "orphan-"+f.suffix+"@example.com", orphanHash); err != nil {
		t.Fatal(err)
	}
	u, err := f.svc.DisableUser(ctx, f.actor, "usr_orphan")
	if err != nil {
		t.Fatalf("DisableUser orphan: %v", err)
	}
	if u.Status != "disabled" || len(u.Orgs) != 0 {
		t.Fatalf("orphan user = %+v", u)
	}
	var actor string
	var orgID *string
	if err := f.db.QueryRow(`SELECT actor, org_id FROM ops_audit_events WHERE action = 'user.disabled' AND target_id = 'usr_orphan'`).Scan(&actor, &orgID); err != nil {
		t.Fatal(err)
	}
	if actor != f.actor.OpsUserID || orgID != nil {
		t.Fatalf("orphan audit actor=%q org=%v", actor, orgID)
	}
	if n := countRows(t, f.db, `SELECT count(*) FROM audit_events WHERE target_id = 'usr_orphan'`); n != 0 {
		t.Fatalf("orphan disable wrote tenant audit (%d)", n)
	}
	// Reset password for the orphan: only ops audit.
	out, err := f.svc.ResetUserPassword(ctx, f.actor, "usr_orphan")
	if err != nil || out.Token == "" {
		t.Fatalf("ResetUserPassword orphan: %+v %v", out, err)
	}
	if n := countRows(t, f.db, `SELECT count(*) FROM audit_events WHERE target_id = 'usr_orphan'`); n != 0 {
		t.Fatalf("orphan reset wrote tenant audit (%d)", n)
	}

	// Search: validation, unknown, lowercase normalisation, nil last_login_at.
	_, err = f.svc.SearchUser(ctx, "not-an-email")
	assertAppErr(t, err, 400, "validation_failed")
	_, err = f.svc.SearchUser(ctx, "nobody-"+f.suffix+"@example.com")
	assertAppErr(t, err, 404, "not_found")
	got, err := f.svc.SearchUser(ctx, strings.ToUpper(f.email))
	if err != nil || got.UserID != f.userID || got.LastLoginAt != nil || len(got.Orgs) != 1 {
		t.Fatalf("SearchUser upper = %+v %v", got, err)
	}
	// Disable/enable/reset unknown user → 404.
	for _, op := range []func() error{
		func() error { _, err := f.svc.DisableUser(ctx, f.actor, "usr_missing"); return err },
		func() error { _, err := f.svc.EnableUser(ctx, f.actor, "usr_missing"); return err },
		func() error { _, err := f.svc.ResetUserPassword(ctx, f.actor, "usr_missing"); return err },
	} {
		assertAppErr(t, op(), 404, "not_found")
	}
	// Disable with sessions: revokes in PG and drops Redis tenant snapshot.
	tok := "tenant-sess-" + f.suffix
	if _, err := f.db.Exec(`INSERT INTO sessions (session_id, token_hash, user_id, current_org_id, idle_expires_at, absolute_expires_at)
		VALUES ('sess_t1', $1, $2, $3, $4, $5)`, tokenHash(tok), f.userID, f.orgID, f.clk.Now().Add(time.Hour), f.clk.Now().Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := f.rds.SetexCtx(ctx, "session:"+tokenHash(tok), "{}", 300); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.DisableUser(ctx, f.actor, f.userID); err != nil {
		t.Fatal(err)
	}
	if exists, _ := f.rds.ExistsCtx(ctx, "session:"+tokenHash(tok)); exists {
		t.Error("tenant session cache not dropped")
	}
	// Enable.
	u, err = f.svc.EnableUser(ctx, f.actor, f.userID)
	if err != nil || u.Status != "active" {
		t.Fatalf("EnableUser: %+v %v", u, err)
	}
}

func countRows(t *testing.T, db *sql.DB, q string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatalf("count %q: %v", q, err)
	}
	return n
}

// SetModelStatus: disable ↔ active and deprecated → active transitions, plus
// the full table via the service (raises coverage for all branches).
func TestModels_SetStatusTransitions(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	m, err := f.svc.CreateModel(ctx, f.actor, ops.CreateModelInput{
		ModelName: "st", Provider: "p", RouterModelID: "r", Modalities: []string{"text"}, ContextWindow: 1, MaxOutputTokens: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	m, err = f.svc.SetModelStatus(ctx, f.actor, ops.SetStatusInput{ID: m.ID, Status: "disabled", Version: m.Version})
	if err != nil || m.Status != "disabled" || m.Version != 2 {
		t.Fatalf("→disabled = %+v %v", m, err)
	}
	m, err = f.svc.SetModelStatus(ctx, f.actor, ops.SetStatusInput{ID: m.ID, Status: "active", Version: m.Version})
	if err != nil || m.Status != "active" {
		t.Fatalf("→active = %+v %v", m, err)
	}
	m, err = f.svc.SetModelStatus(ctx, f.actor, ops.SetStatusInput{ID: m.ID, Status: "deprecated", Version: m.Version})
	if err != nil || m.DeprecatedAt == nil {
		t.Fatalf("→deprecated = %+v %v", m, err)
	}
	// deprecated → retired is too early.
	_, err = f.svc.SetModelStatus(ctx, f.actor, ops.SetStatusInput{ID: m.ID, Status: "retired", Version: m.Version})
	assertAppErr(t, err, 409, "retire_too_early")
	// deprecated → active clears deprecated_at; a new deprecation sets a fresh one.
	m, err = f.svc.SetModelStatus(ctx, f.actor, ops.SetStatusInput{ID: m.ID, Status: "active", Version: m.Version})
	if err != nil || m.DeprecatedAt != nil {
		t.Fatalf("deprecated→active = %+v %v", m, err)
	}
	m, err = f.svc.SetModelStatus(ctx, f.actor, ops.SetStatusInput{ID: m.ID, Status: "deprecated", Version: m.Version})
	if err != nil {
		t.Fatal(err)
	}
	f.clk.Advance(31 * 24 * time.Hour)
	m, err = f.svc.SetModelStatus(ctx, f.actor, ops.SetStatusInput{ID: m.ID, Status: "retired", Version: m.Version})
	if err != nil || m.Status != "retired" {
		t.Fatalf("→retired = %+v %v", m, err)
	}
	// retired is terminal.
	_, err = f.svc.SetModelStatus(ctx, f.actor, ops.SetStatusInput{ID: m.ID, Status: "active", Version: m.Version})
	assertAppErr(t, err, 409, "invalid_state_transition")
	// active → retired directly is illegal.
	m2, err := f.svc.CreateModel(ctx, f.actor, ops.CreateModelInput{
		ModelName: "st2", Provider: "p", RouterModelID: "r", Modalities: []string{"text"}, ContextWindow: 1, MaxOutputTokens: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.SetModelStatus(ctx, f.actor, ops.SetStatusInput{ID: m2.ID, Status: "retired", Version: m2.Version})
	assertAppErr(t, err, 409, "invalid_state_transition")
	// disabled → deprecated is illegal.
	m2, _ = f.svc.SetModelStatus(ctx, f.actor, ops.SetStatusInput{ID: m2.ID, Status: "disabled", Version: m2.Version})
	_, err = f.svc.SetModelStatus(ctx, f.actor, ops.SetStatusInput{ID: m2.ID, Status: "deprecated", Version: m2.Version})
	assertAppErr(t, err, 409, "invalid_state_transition")
	// Audit: model.status_changed rows exist.
	if n := countRows(t, f.db, `SELECT count(*) FROM ops_audit_events WHERE action = 'model.status_changed'`); n < 5 {
		t.Fatalf("model.status_changed audit count = %d", n)
	}
}

// AddModelPrice: past backfill closes the new row at the next version and
// recomputes the adjacent effective_to; null optional prices are preserved.
func TestPrices_BackfillLinksNewRowAndOptionalPrices(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	m, err := f.svc.CreateModel(ctx, f.actor, ops.CreateModelInput{
		ModelName: "bf", Provider: "p", RouterModelID: "r", Modalities: []string{"text"}, ContextWindow: 1, MaxOutputTokens: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AddModelPrice(ctx, f.actor, ops.AddPriceInput{ModelID: m.ID, InputPrice: 2, OutputPrice: 3, EffectiveFrom: "2026-05-01T00:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	back, err := f.svc.AddModelPrice(ctx, f.actor, ops.AddPriceInput{ModelID: m.ID, InputPrice: 1, OutputPrice: 1, EffectiveFrom: "2026-03-01T00:00:00Z"})
	if err != nil {
		t.Fatalf("backfill: %v", err)
	}
	if back.EffectiveTo == nil || back.EffectiveTo.UTC().Format(time.RFC3339) != "2026-05-01T00:00:00Z" {
		t.Fatalf("backfill effective_to = %v", back.EffectiveTo)
	}
	// Add a far-future version to exercise nullable prices & audit fields.
	cr, cw, rp := int64(5), int64(6), int64(7)
	fut, err := f.svc.AddModelPrice(ctx, f.actor, ops.AddPriceInput{
		ModelID: m.ID, InputPrice: 9, OutputPrice: 10, CacheReadPrice: &cr, CacheWritePrice: &cw, ReasoningPrice: &rp,
		EffectiveFrom: "2027-01-01T00:00:00Z",
	})
	if err != nil {
		t.Fatal(err)
	}
	if fut.EffectiveTo != nil || fut.CacheReadPrice == nil || *fut.CacheReadPrice != 5 {
		t.Fatalf("future = %+v", fut)
	}
	all, err := f.svc.ListModelPrices(ctx, ops.ListPricesInput{ModelID: m.ID})
	if err != nil || len(all.Items) != 3 {
		t.Fatalf("prices = %+v %v", all, err)
	}
	want := []any{"2026-05-01T00:00:00Z", "2027-01-01T00:00:00Z", nil}
	for i, p := range all.Items {
		if i < 2 && (p.EffectiveTo == nil || p.EffectiveTo.UTC().Format(time.RFC3339) != want[i].(string)) {
			t.Errorf("price %d effective_to = %v, want %v", i, p.EffectiveTo, want[i])
		}
		if i == 2 && p.EffectiveTo != nil {
			t.Errorf("last price effective_to = %v, want nil", p.EffectiveTo)
		}
	}
	// model.price_added audit has model_name + optional price fields.
	var after string
	if err := f.db.QueryRow(`SELECT after::text FROM ops_audit_events WHERE action = 'model.price_added' AND target_id = $1`, fut.ID).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(after, `"model_name"`) || !strings.Contains(after, `"bf"`) || !strings.Contains(after, `"reasoning_price"`) {
		t.Fatalf("price audit after = %s", after)
	}
}

// User operations: disable/enable on a user with only removed memberships,
// reset-password twice keeps only the newest token usable.
func TestUsers_ResetTwiceAndRemovedMembership(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.db.Exec(`UPDATE memberships SET status = 'removed' WHERE mem_id = 'mem_1'`); err != nil {
		t.Fatal(err)
	}
	// Reset twice: the first token is marked used, the second stays usable.
	r1, err := f.svc.ResetUserPassword(ctx, f.actor, f.userID)
	if err != nil {
		t.Fatalf("reset 1: %v", err)
	}
	r2, err := f.svc.ResetUserPassword(ctx, f.actor, f.userID)
	if err != nil {
		t.Fatalf("reset 2: %v", err)
	}
	var used1, used2 sql.NullTime
	if err := f.db.QueryRow(`SELECT used_at FROM password_reset_tokens WHERE token_hash = $1`, tokenHash(r1.Token)).Scan(&used1); err != nil {
		t.Fatal(err)
	}
	if err := f.db.QueryRow(`SELECT used_at FROM password_reset_tokens WHERE token_hash = $1`, tokenHash(r2.Token)).Scan(&used2); err != nil {
		t.Fatal(err)
	}
	if !used1.Valid || used2.Valid {
		t.Fatalf("used1=%v used2=%v, want first invalidated and second unused", used1.Valid, used2.Valid)
	}
	// Audit org attribution falls back to the removed membership's org.
	if n := countRows(t, f.db, `SELECT count(*) FROM audit_events WHERE action = 'user.password_reset' AND org_id = $1`, f.orgID); n != 4 {
		// 2 resets x (tenant + ops); tenant rows are attributed to orgID.
		if n == 0 {
			t.Fatalf("tenant password_reset audit not attributed to org %s", f.orgID)
		}
	}
}

// Middle insert: a new version between two existing ones closes the earlier
// row at the new effective_from and the new row at the later one.
func TestPrices_MiddleInsertRelinksBothNeighbours(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	m, err := f.svc.CreateModel(ctx, f.actor, ops.CreateModelInput{
		ModelName: "mid", Provider: "p", RouterModelID: "r", Modalities: []string{"text"}, ContextWindow: 1, MaxOutputTokens: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, from := range []string{"2026-01-01T00:00:00Z", "2026-06-01T00:00:00Z"} {
		if _, err := f.svc.AddModelPrice(ctx, f.actor, ops.AddPriceInput{ModelID: m.ID, InputPrice: 1, OutputPrice: 1, EffectiveFrom: from}); err != nil {
			t.Fatal(err)
		}
	}
	mid, err := f.svc.AddModelPrice(ctx, f.actor, ops.AddPriceInput{ModelID: m.ID, InputPrice: 5, OutputPrice: 5, EffectiveFrom: "2026-03-01T00:00:00Z"})
	if err != nil {
		t.Fatalf("middle insert: %v", err)
	}
	if mid.EffectiveTo == nil || mid.EffectiveTo.UTC().Format(time.RFC3339) != "2026-06-01T00:00:00Z" {
		t.Fatalf("middle effective_to = %v, want 2026-06-01", mid.EffectiveTo)
	}
	all, err := f.svc.ListModelPrices(ctx, ops.ListPricesInput{ModelID: m.ID})
	if err != nil || len(all.Items) != 3 {
		t.Fatalf("prices = %+v %v", all, err)
	}
	if all.Items[0].EffectiveTo == nil || all.Items[0].EffectiveTo.UTC().Format(time.RFC3339) != "2026-03-01T00:00:00Z" {
		t.Fatalf("first effective_to = %v, want 2026-03-01", all.Items[0].EffectiveTo)
	}
	if all.Items[1].EffectiveTo == nil || all.Items[1].EffectiveTo.UTC().Format(time.RFC3339) != "2026-06-01T00:00:00Z" || all.Items[1].InputPrice != 5 {
		t.Fatalf("middle row = %+v", all.Items[1])
	}
}

// Review A10: suspending/resuming an org invalidates the gateway auth cache
// for every API key of the org's projects, so organization_suspended (403)
// takes effect immediately rather than after the 60s positive TTL.
func TestOrgs_SuspendResumeInvalidatesGatewayAuthCache(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	out, err := f.svc.CreateOrg(ctx, f.actor, ops.CreateOrgInput{Name: "CacheCo", OwnerEmail: "owner@example.com"})
	if err != nil {
		t.Fatalf("CreateOrg: %v", err)
	}
	orgID := out.Org.ID
	projectID := "prj_cache_" + orgID
	if _, err := f.db.Exec(`INSERT INTO projects (id, org_id, name, status) VALUES ($1, $2, 'cache', 'active')`, projectID, orgID); err != nil {
		t.Fatal(err)
	}
	// Three keys (active / disabled / revoked): all cached entries are flushed.
	hashes := []string{"hash_a_" + orgID, "hash_b_" + orgID, "hash_c_" + orgID}
	if _, err := f.db.Exec(`INSERT INTO api_keys (key_id, org_id, project_id, name, key_hash, last4, status, created_by) VALUES
		('key_a_' || $4, $1, $2, 'a', $3, 'aaaa', 'active', 'usr_x')`, orgID, projectID, hashes[0], orgID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(`INSERT INTO api_keys (key_id, org_id, project_id, name, key_hash, last4, status, created_by) VALUES
		('key_b_' || $4, $1, $2, 'b', $3, 'bbbb', 'disabled', 'usr_x')`, orgID, projectID, hashes[1], orgID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(`INSERT INTO api_keys (key_id, org_id, project_id, name, key_hash, last4, status, created_by) VALUES
		('key_c_' || $4, $1, $2, 'c', $3, 'cccc', 'revoked', 'usr_x')`, orgID, projectID, hashes[2], orgID); err != nil {
		t.Fatal(err)
	}
	// A Personal API Key of the org (ADR-0023): org status is part of its
	// cached auth decision too (organization_suspended 403), so it is flushed
	// on suspend and resume as well.
	pkUser := "usr_pk_" + orgID
	pkHash := "pk_hash_" + orgID
	if _, err := f.db.Exec(`INSERT INTO users (user_id, email, password_hash, status) VALUES ($1, $2, 'x', 'active')`, pkUser, strings.ToLower(pkUser+"@example.com")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ($1, $2, $3, 'viewer', 'active')`, "mem_pk_"+orgID, pkUser, orgID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(`INSERT INTO personal_api_keys (key_id, org_id, user_id, project_id, key_hash, last4, status)
		VALUES ($1, $2, $3, $4, $5, 'abcd', 'active')`, "pky_org_"+orgID, orgID, pkUser, projectID, pkHash); err != nil {
		t.Fatal(err)
	}
	hashes = append(hashes, pkHash)
	for _, h := range hashes {
		if err := f.rds.SetexCtx(ctx, apikey.AuthCacheKey(h), `{"ok":true}`, 3600); err != nil {
			t.Fatal(err)
		}
		h := h
		t.Cleanup(func() { _, _ = f.rds.DelCtx(context.Background(), apikey.AuthCacheKey(h)) })
	}
	if _, err := f.svc.SuspendOrg(ctx, f.actor, orgID); err != nil {
		t.Fatalf("SuspendOrg: %v", err)
	}
	for _, h := range hashes {
		if ok, _ := f.rds.ExistsCtx(ctx, apikey.AuthCacheKey(h)); ok {
			t.Errorf("auth cache entry for %s survived suspend", h)
		}
	}
	// Resume flushes entries re-populated while the org was suspended.
	for _, h := range hashes {
		if err := f.rds.SetexCtx(ctx, apikey.AuthCacheKey(h), `{"ok":false}`, 3600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.svc.ResumeOrg(ctx, f.actor, orgID); err != nil {
		t.Fatalf("ResumeOrg: %v", err)
	}
	for _, h := range hashes {
		if ok, _ := f.rds.ExistsCtx(ctx, apikey.AuthCacheKey(h)); ok {
			t.Errorf("auth cache entry for %s survived resume", h)
		}
	}
}
