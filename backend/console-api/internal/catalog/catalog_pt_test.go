package catalog_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/catalog"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/ptcalc"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
)

// T-PQ-08 / T-PQ-10 (console catalog): GET /models items carry
// pt_multiplier_micro and discounted pt unit prices computed from the current
// price version × multiplier (half-up), null when the source price is null;
// sort=price orders by input_price ascending then model_name with a stable
// cursor; budget filters non_budget (multiplier 0) / budget (> 0).
func TestConsoleListModels_PTMultiplierDiscountSortAndBudget(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	svc := catalog.NewService(db, clock.NewFake(now))
	org := "org_01CATALOGPT00000000000000001"
	stmts := []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO organizations (id, name) VALUES ($1, 'A')`, []any{org}},
		{`INSERT INTO users (user_id, email, password_hash, status) VALUES ('usr_pt', 'pt@example.com', 'x', 'active')`, nil},
		{`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ('mem_pt', 'usr_pt', $1, $2, 'active')`, []any{org, rbac.RoleViewer}},
		// alpha: multiplier 1.5 with full price components (old+current+future).
		{`INSERT INTO models (id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens, status, pt_multiplier_micro, created_at) VALUES
			('mdl_pa', 'alpha', 'openai', 'r-a', ARRAY['text'], 128000, 4096, 'active', 1500000, $1),
			('mdl_pb', 'beta', 'anthropic', 'r-b', ARRAY['text'], 200000, 8192, 'deprecated', 0, $1),
			('mdl_pc', 'gamma', 'internal', 'r-c', ARRAY['text'], 8000, 1000, 'active', 1000000, $1),
			('mdl_pd', 'delta', 'internal', 'r-d', ARRAY['text'], 8000, 1000, 'active', 800000, $1),
			('mdl_pe', 'epsilon', 'internal', 'r-e', ARRAY['text'], 8000, 1000, 'disabled', 0, $1)`, []any{now}},
		{`INSERT INTO model_prices (id, model_id, input_price, output_price, cache_read_price, cache_write_price, effective_from, effective_to) VALUES
			('mpx_pa1', 'mdl_pa', 100, 200, NULL, NULL, $1, $2),
			('mpx_pa2', 'mdl_pa', 1000000, 2000000, 250000, 1250000, $2, $3),
			('mpx_pa3', 'mdl_pa', 3, 4, NULL, NULL, $3, NULL),
			('mpx_pb1', 'mdl_pb', 500000, 1000000, NULL, NULL, $2, NULL),
			('mpx_pd1', 'mdl_pd', 2000000, 4000000, 500000, NULL, $2, NULL)`,
			[]any{now.Add(-72 * time.Hour), now.Add(-12 * time.Hour), now.Add(time.Hour)}},
		// epsilon is disabled — excluded; gamma has no price version.
		{`INSERT INTO model_prices (id, model_id, input_price, output_price, effective_from) VALUES ('mpx_pe1', 'mdl_pe', 1, 1, $1)`, []any{now.Add(-time.Hour)}},
	}
	for _, s := range stmts {
		if _, err := db.Exec(s.sql, s.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	sess := &auth.Session{UserID: "usr_pt", CurrentOrgID: org, Role: rbac.RoleViewer}
	ctx := context.Background()

	page, err := svc.ListModels(ctx, sess, catalog.ListInput{})
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]catalog.Model{}
	for _, m := range page.Items {
		byName[m.ModelName] = m
	}
	if len(byName) != 4 {
		t.Fatalf("models = %d (%v), want 4 callable", len(byName), page.Items)
	}

	alpha := byName["alpha"]
	if alpha.PTMultiplierMicro != 1_500_000 {
		t.Errorf("alpha multiplier = %d, want 1500000", alpha.PTMultiplierMicro)
	}
	if alpha.Price == nil || alpha.Price.CacheReadPrice == nil || *alpha.Price.CacheReadPrice != 250000 {
		t.Fatalf("alpha current price cache_read = %+v", alpha.Price)
	}
	// Discounted pt unit prices: 1e6×1.5, 2e6×1.5, 250000×1.5 (v1 bills only
	// input/output/cache_read; cache_write is not surfaced on the console).
	wantPT := ptcalc.DiscountPrices(ptcalc.UnitPrices{
		Input: 1000000, Output: 2000000, CacheRead: int64Ptr(250000),
	}, 1_500_000)
	if alpha.PTPrices == nil || alpha.PTPrices.Input != wantPT.Input || alpha.PTPrices.Output != wantPT.Output {
		t.Fatalf("alpha pt prices = %+v, want %+v", alpha.PTPrices, wantPT)
	}
	if alpha.PTPrices.CacheRead == nil || *alpha.PTPrices.CacheRead != 375000 {
		t.Errorf("alpha pt cache read = %v, want 375000", alpha.PTPrices.CacheRead)
	}
	if alpha.PTPrices.CacheWrite != nil {
		t.Errorf("alpha pt cache write = %v, want nil (cache write not surfaced)", *alpha.PTPrices.CacheWrite)
	}

	// beta: non-budget (multiplier 0) → pt prices are 0 (cache read null stays null).
	beta := byName["beta"]
	if beta.PTMultiplierMicro != 0 || beta.PTPrices == nil || beta.PTPrices.Input != 0 || beta.PTPrices.Output != 0 {
		t.Fatalf("beta pt prices = %+v multiplier=%d, want 0/0", beta.PTPrices, beta.PTMultiplierMicro)
	}
	if beta.PTPrices.CacheRead != nil {
		t.Errorf("beta pt cache read = %v, want nil (source price null)", *beta.PTPrices.CacheRead)
	}

	// gamma: no current price version → no price, no pt prices (nil).
	gamma := byName["gamma"]
	if gamma.Price != nil || gamma.PTPrices != nil {
		t.Fatalf("gamma price=%+v pt=%+v, want nil/nil", gamma.Price, gamma.PTPrices)
	}

	// delta: 0.8 multiplier with rounding (500000×0.8 = 400000 exact; input 2e6×.8 = 1.6e6).
	delta := byName["delta"]
	if delta.PTPrices == nil || delta.PTPrices.Input != 1600000 || delta.PTPrices.Output != 3200000 || delta.PTPrices.CacheRead == nil || *delta.PTPrices.CacheRead != 400000 {
		t.Fatalf("delta pt prices = %+v", delta.PTPrices)
	}
	if delta.PTPrices.CacheWrite != nil {
		t.Errorf("delta pt cache write = %v, want nil", *delta.PTPrices.CacheWrite)
	}

	// Budget filter: non_budget = multiplier 0 only; budget = multiplier > 0.
	nonBudget, err := svc.ListModels(ctx, sess, catalog.ListInput{Budget: "non_budget"})
	if err != nil || len(nonBudget.Items) != 1 || nonBudget.Items[0].ModelName != "beta" {
		t.Fatalf("budget=non_budget items = %+v err=%v", nonBudget, err)
	}
	budget, err := svc.ListModels(ctx, sess, catalog.ListInput{Budget: "budget"})
	if err != nil || len(budget.Items) != 3 {
		t.Fatalf("budget=budget items = %+v err=%v", budget, err)
	}
	for _, m := range budget.Items {
		if m.ModelName == "beta" || m.PTMultiplierMicro == 0 {
			t.Errorf("budget=budget included non-budget model %s", m.ModelName)
		}
	}
	// budget filter composes with q and cursor.
	combo, err := svc.ListModels(ctx, sess, catalog.ListInput{Budget: "budget", Q: "a", Limit: 1})
	if err != nil || len(combo.Items) != 1 || combo.NextCursor == nil {
		t.Fatalf("budget+q page1 = %+v err=%v", combo, err)
	}
	combo2, err := svc.ListModels(ctx, sess, catalog.ListInput{Budget: "budget", Q: "a", Limit: 1, Cursor: *combo.NextCursor})
	if err != nil || len(combo2.Items) != 1 || combo2.Items[0].ModelName == combo.Items[0].ModelName {
		t.Fatalf("budget+q page2 = %+v err=%v", combo2, err)
	}

	// sort=price: input_price ascending, ties by model_name; models without a
	// current price sort last.
	byPrice, err := svc.ListModels(ctx, sess, catalog.ListInput{Sort: "price"})
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, m := range byPrice.Items {
		order = append(order, m.ModelName)
	}
	// beta 500000 < alpha 1000000 < delta 2000000 < gamma (no price).
	if got := join(order); got != "beta,alpha,delta,gamma" {
		t.Fatalf("sort=price order = %s, want beta,alpha,delta,gamma", got)
	}

	// sort=price cursor pagination is stable across pages (limit 2 → 2 pages).
	p1, err := svc.ListModels(ctx, sess, catalog.ListInput{Sort: "price", Limit: 2})
	if err != nil || len(p1.Items) != 2 || p1.NextCursor == nil {
		t.Fatalf("price page1 = %+v err=%v", p1, err)
	}
	if p1.Items[0].ModelName != "beta" || p1.Items[1].ModelName != "alpha" {
		t.Fatalf("price page1 order = %s,%s", p1.Items[0].ModelName, p1.Items[1].ModelName)
	}
	p2, err := svc.ListModels(ctx, sess, catalog.ListInput{Sort: "price", Limit: 2, Cursor: *p1.NextCursor})
	if err != nil || len(p2.Items) != 2 || p2.NextCursor != nil {
		t.Fatalf("price page2 = %+v err=%v", p2, err)
	}
	if p2.Items[0].ModelName != "delta" || p2.Items[1].ModelName != "gamma" {
		t.Fatalf("price page2 order = %s,%s", p2.Items[0].ModelName, p2.Items[1].ModelName)
	}

	// Invalid sort / budget -> 400 validation_failed with the param.
	for _, tc := range []struct {
		in    catalog.ListInput
		param string
	}{
		{catalog.ListInput{Sort: "bogus"}, "sort"},
		{catalog.ListInput{Budget: "bogus"}, "budget"},
		// A cursor issued for sort=price is rejected on sort=name (and vice versa).
		{catalog.ListInput{Sort: "name", Cursor: *p1.NextCursor}, "cursor"},
	} {
		_, err := svc.ListModels(ctx, sess, tc.in)
		var aerr *apperror.Error
		if !errors.As(err, &aerr) || aerr.Code != "validation_failed" || aerr.Param == nil || *aerr.Param != tc.param {
			t.Errorf("ListModels(%+v) err = %v, want validation_failed param %s", tc.in, err, tc.param)
		}
	}
	// A sort=name cursor used with sort=name still works (compat).
	nameP1, err := svc.ListModels(ctx, sess, catalog.ListInput{Limit: 1})
	if err != nil || nameP1.NextCursor == nil {
		t.Fatalf("name page1 = %+v err=%v", nameP1, err)
	}
	nameP2, err := svc.ListModels(ctx, sess, catalog.ListInput{Limit: 1, Sort: "name", Cursor: *nameP1.NextCursor})
	if err != nil || len(nameP2.Items) != 1 || nameP2.Items[0].ModelName != "beta" {
		t.Fatalf("name page2 = %+v err=%v", nameP2, err)
	}

	// Summary: counts over callable models regardless of price; max/min input
	// price over models with a current price; tie → smallest model_name.
	sum, err := svc.Summary(ctx, sess)
	if err != nil {
		t.Fatal(err)
	}
	if sum.AvailableCount != 4 || sum.NonBudgetCount != 1 {
		t.Errorf("summary counts = %d/%d, want 4/1", sum.AvailableCount, sum.NonBudgetCount)
	}
	if sum.MaxInputPrice == nil || sum.MaxInputPrice.ModelName != "delta" || sum.MaxInputPrice.InputPrice != 2000000 {
		t.Errorf("summary max = %+v, want delta 2000000", sum.MaxInputPrice)
	}
	if sum.MinInputPrice == nil || sum.MinInputPrice.ModelName != "beta" || sum.MinInputPrice.InputPrice != 500000 {
		t.Errorf("summary min = %+v, want beta 500000", sum.MinInputPrice)
	}
}

func TestConsoleSummary_EmptyAndTieBreak(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	svc := catalog.NewService(db, clock.NewFake(now))
	org := "org_01CATALOGPT00000000000000002"
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO organizations (id, name) VALUES ($1, 'A')`, []any{org}},
		{`INSERT INTO users (user_id, email, password_hash, status) VALUES ('usr_pt2', 'pt2@example.com', 'x', 'active')`, nil},
		{`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ('mem_pt2', 'usr_pt2', $1, $2, 'active')`, []any{org, rbac.RoleDeveloper}},
	} {
		if _, err := db.Exec(q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	sess := &auth.Session{UserID: "usr_pt2", CurrentOrgID: org, Role: rbac.RoleDeveloper}
	ctx := context.Background()

	// No callable models: zero counts, null prices.
	empty, err := svc.Summary(ctx, sess)
	if err != nil {
		t.Fatal(err)
	}
	if empty.AvailableCount != 0 || empty.NonBudgetCount != 0 || empty.MaxInputPrice != nil || empty.MinInputPrice != nil {
		t.Fatalf("empty summary = %+v", empty)
	}

	// Two models share the same input price and one has no price; a disabled
	// model must never appear in summary.
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO models (id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens, status, pt_multiplier_micro, created_at) VALUES
			('mdl_z', 'zeta', 'p', 'rz', ARRAY['text'], 1, 1, 'active', 1000000, $1),
			('mdl_y', 'yankee', 'p', 'ry', ARRAY['text'], 1, 1, 'active', 0, $1),
			('mdl_x', 'xray', 'p', 'rx', ARRAY['text'], 1, 1, 'deprecated', 1000000, $1),
			('mdl_w', 'whiskey', 'p', 'rw', ARRAY['text'], 1, 1, 'disabled', 0, $1)`,
			[]any{now}},
		{`INSERT INTO model_prices (id, model_id, input_price, output_price, effective_from) VALUES
			('mpx_z', 'mdl_z', 750000, 1, $1),
			('mpx_y', 'mdl_y', 750000, 1, $1),
			('mpx_w', 'mdl_w', 9999999, 1, $1)`, []any{now.Add(-time.Hour)}},
	} {
		if _, err := db.Exec(q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	sum, err := svc.Summary(ctx, sess)
	if err != nil {
		t.Fatal(err)
	}
	if sum.AvailableCount != 3 || sum.NonBudgetCount != 1 {
		t.Errorf("counts = %d/%d, want 3/1 (xray deprecated callable, whiskey disabled excluded)", sum.AvailableCount, sum.NonBudgetCount)
	}
	if sum.MaxInputPrice == nil || sum.MaxInputPrice.ModelName != "yankee" || sum.MaxInputPrice.InputPrice != 750000 {
		t.Errorf("max tie = %+v, want yankee 750000", sum.MaxInputPrice)
	}
	if sum.MinInputPrice == nil || sum.MinInputPrice.ModelName != "yankee" || sum.MinInputPrice.InputPrice != 750000 {
		t.Errorf("min tie = %+v, want yankee 750000", sum.MinInputPrice)
	}
}

func int64Ptr(v int64) *int64 { return &v }

func join(parts []string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += ","
		}
		out += p
	}
	return out
}
