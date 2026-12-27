package server_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/rbac"
)

// T-PQ-08 (console HTTP): GET /models items carry pt_multiplier_micro and the
// discounted pt unit prices (nullable when the source price is null), support
// sort=price with stable cursor pagination and the budget filter; GET
// /models/summary returns the callable/non-budget counts and max/min input
// price. All four roles can read both endpoints.
func TestHTTP_ModelsPTExtensionSortBudgetSummary(t *testing.T) {
	e, _ := startServer(t)
	now := time.Now().UTC()
	stmts := []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO models (id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens, status, pt_multiplier_micro, created_at) VALUES
			('mdl_pt_a', 'alpha', 'openai', 'secret-a', ARRAY['text','image'], 128000, 4096, 'active', 1500000, $1),
			('mdl_pt_b', 'beta', 'anthropic', 'secret-b', ARRAY['text'], 200000, 8192, 'deprecated', 0, $1),
			('mdl_pt_c', 'gamma', 'internal', 'secret-c', ARRAY['text'], 8000, 1000, 'active', 1000000, $1),
			('mdl_pt_d', 'delta', 'internal', 'secret-d', ARRAY['text'], 8000, 1000, 'active', 800000, $1),
			('mdl_pt_e', 'epsilon', 'internal', 'secret-e', ARRAY['text'], 8000, 1000, 'disabled', 0, $1)`, []any{now}},
		{`INSERT INTO model_prices (id, model_id, input_price, output_price, cache_read_price, cache_write_price, effective_from) VALUES
			('mpx_pt_a', 'mdl_pt_a', 1000000, 2000000, 250000, 1250000, $1),
			('mpx_pt_b', 'mdl_pt_b', 500000, 1000000, NULL, NULL, $1),
			('mpx_pt_d', 'mdl_pt_d', 2000000, 4000000, 500000, NULL, $1),
			('mpx_pt_e', 'mdl_pt_e', 1, 1, NULL, NULL, $1)`, []any{now.Add(-time.Hour)}},
	}
	for _, s := range stmts {
		if _, err := e.db.Exec(s.sql, s.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	e.seedUser("usr_pt_dev", "mem_pt_dev", "pt-dev@example.com", rbac.RoleDeveloper)
	e.seedUser("usr_pt_viewer", "mem_pt_viewer", "pt-viewer@example.com", rbac.RoleViewer)

	type resp struct {
		Items      []map[string]any `json:"items"`
		NextCursor *string          `json:"next_cursor"`
	}
	get := func(path string, cookies []*http.Cookie) resp {
		t.Helper()
		r, body := e.doJSON(http.MethodGet, path, nil, cookies, "")
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET %s = %d %s", path, r.StatusCode, body)
		}
		var out resp
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatalf("GET %s decode: %v (%s)", path, err, body)
		}
		return out
	}

	ownerCookies, _ := e.login(e.email, e.pw)
	devCookies, _ := e.login("pt-dev@example.com", e.pw)
	viewerCookies, _ := e.login("pt-viewer@example.com", e.pw)

	// All roles can read /models and /models/summary.
	for _, c := range [][]*http.Cookie{ownerCookies, devCookies, viewerCookies} {
		if r, body := e.doJSON(http.MethodGet, "/console/api/models", nil, c, ""); r.StatusCode != http.StatusOK {
			t.Fatalf("GET /models = %d %s", r.StatusCode, body)
		}
		if r, body := e.doJSON(http.MethodGet, "/console/api/models/summary", nil, c, ""); r.StatusCode != http.StatusOK {
			t.Fatalf("GET /models/summary = %d %s", r.StatusCode, body)
		}
	}

	all := get("/console/api/models", viewerCookies)
	if len(all.Items) != 4 {
		t.Fatalf("models = %d items (%v), want 4 callable", len(all.Items), all.Items)
	}
	byID := map[string]map[string]any{}
	for _, it := range all.Items {
		byID[it["id"].(string)] = it
		if _, hasRouter := it["router_model_id"]; hasRouter {
			t.Errorf("item exposes router_model_id: %v", it)
		}
	}

	alpha := byID["alpha"]
	if alpha["pt_multiplier_micro"] != float64(1500000) {
		t.Fatalf("alpha pt_multiplier_micro = %v, want 1500000", alpha["pt_multiplier_micro"])
	}
	if alpha["pt_input_price"] != float64(1500000) || alpha["pt_output_price"] != float64(3000000) {
		t.Errorf("alpha pt prices = %v / %v, want 1500000 / 3000000", alpha["pt_input_price"], alpha["pt_output_price"])
	}
	if alpha["pt_cache_read_price"] != float64(375000) {
		t.Errorf("alpha pt_cache_read_price = %v, want 375000", alpha["pt_cache_read_price"])
	}
	price := alpha["price"].(map[string]any)
	if price["cache_read_price"] != float64(250000) {
		t.Errorf("alpha price.cache_read_price = %v, want 250000", price["cache_read_price"])
	}
	// Cache write is not billed in v1 and is not part of the console model
	// payload (only the ops model price contract keeps cache_write_price).
	if _, ok := alpha["pt_cache_write_price"]; ok {
		t.Errorf("alpha exposes pt_cache_write_price: %v", alpha["pt_cache_write_price"])
	}
	if _, ok := price["cache_write_price"]; ok {
		t.Errorf("alpha price exposes cache_write_price: %v", price["cache_write_price"])
	}

	// beta: multiplier 0 → pt prices are 0; nullable cache read/write stay null.
	beta := byID["beta"]
	if beta["pt_multiplier_micro"] != float64(0) || beta["pt_input_price"] != float64(0) || beta["pt_output_price"] != float64(0) {
		t.Errorf("beta multiplier/pt prices = %v %v %v", beta["pt_multiplier_micro"], beta["pt_input_price"], beta["pt_output_price"])
	}
	if beta["pt_cache_read_price"] != nil {
		t.Errorf("beta pt_cache_read_price = %v, want null", beta["pt_cache_read_price"])
	}

	// gamma: no current price version → pt prices are null (multiplier still returned).
	gamma := byID["gamma"]
	if gamma["pt_multiplier_micro"] != float64(1000000) {
		t.Errorf("gamma multiplier = %v, want 1000000", gamma["pt_multiplier_micro"])
	}
	for _, k := range []string{"pt_input_price", "pt_output_price", "pt_cache_read_price"} {
		if gamma[k] != nil {
			t.Errorf("gamma %s = %v, want null (no current price)", k, gamma[k])
		}
	}

	// budget filter.
	nonBudget := get("/console/api/models?budget=non_budget", viewerCookies)
	if len(nonBudget.Items) != 1 || nonBudget.Items[0]["id"] != "beta" {
		t.Fatalf("budget=non_budget = %v", nonBudget.Items)
	}
	budget := get("/console/api/models?budget=budget", viewerCookies)
	if len(budget.Items) != 3 {
		t.Fatalf("budget=budget = %d items, want 3", len(budget.Items))
	}
	for _, it := range budget.Items {
		if it["id"] == "beta" {
			t.Errorf("budget=budget included beta")
		}
	}

	// sort=price: input_price ascending, ties by model_name, no-price last.
	sorted := get("/console/api/models?sort=price", viewerCookies)
	var names []string
	for _, it := range sorted.Items {
		names = append(names, it["id"].(string))
	}
	if len(names) != 4 || names[0] != "beta" || names[1] != "alpha" || names[2] != "delta" || names[3] != "gamma" {
		t.Fatalf("sort=price order = %v, want [beta alpha delta gamma]", names)
	}
	// Cursor pagination with sort=price is stable across pages.
	p1 := get("/console/api/models?sort=price&limit=2", viewerCookies)
	if len(p1.Items) != 2 || p1.NextCursor == nil {
		t.Fatalf("price page1 = %+v", p1)
	}
	p2 := get("/console/api/models?sort=price&limit=2&cursor="+url.QueryEscape(*p1.NextCursor), viewerCookies)
	if len(p2.Items) != 2 || p2.NextCursor != nil {
		t.Fatalf("price page2 = %+v", p2)
	}
	got := []string{p1.Items[0]["id"].(string), p1.Items[1]["id"].(string), p2.Items[0]["id"].(string), p2.Items[1]["id"].(string)}
	want := []string{"beta", "alpha", "delta", "gamma"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("paged sort=price = %v, want %v", got, want)
		}
	}
	// sort=price composes with q and budget.
	combo := get("/console/api/models?sort=price&budget=budget&q=a", viewerCookies)
	var comboIDs []string
	for _, it := range combo.Items {
		comboIDs = append(comboIDs, it["id"].(string))
	}
	// beta (500k, non-budget excluded), alpha (1M), delta (2M), gamma (no price, contains "a").
	if len(comboIDs) != 3 || comboIDs[0] != "alpha" || comboIDs[1] != "delta" || comboIDs[2] != "gamma" {
		t.Fatalf("sort=price&budget=budget&q=a = %v", comboIDs)
	}

	// Invalid sort/budget → 400 validation_failed param.
	for _, tc := range []struct{ path, param string }{
		{"/console/api/models?sort=bogus", "sort"},
		{"/console/api/models?budget=bogus", "budget"},
		{"/console/api/models?sort=name&cursor=" + url.QueryEscape(*p1.NextCursor), "cursor"},
	} {
		r, body := e.doJSON(http.MethodGet, tc.path, nil, viewerCookies, "")
		if r.StatusCode != http.StatusBadRequest || errorCodeFromBody(t, body) != "validation_failed" {
			t.Errorf("GET %s = %d %s, want 400 validation_failed", tc.path, r.StatusCode, body)
		}
		var env struct {
			Error struct {
				Param *string `json:"param"`
			} `json:"error"`
		}
		_ = json.Unmarshal(body, &env)
		if env.Error.Param == nil || *env.Error.Param != tc.param {
			t.Errorf("GET %s param = %v, want %s", tc.path, env.Error.Param, tc.param)
		}
	}

	// Summary: counts over callable models; max/min input price over priced ones.
	r, body := e.doJSON(http.MethodGet, "/console/api/models/summary", nil, viewerCookies, "")
	if r.StatusCode != http.StatusOK {
		t.Fatalf("summary status = %d %s", r.StatusCode, body)
	}
	var sum struct {
		AvailableCount int64 `json:"available_count"`
		NonBudgetCount int64 `json:"non_budget_count"`
		MaxInputPrice  *struct {
			ModelName  string `json:"model_name"`
			InputPrice int64  `json:"input_price"`
		} `json:"max_input_price"`
		MinInputPrice *struct {
			ModelName  string `json:"model_name"`
			InputPrice int64  `json:"input_price"`
		} `json:"min_input_price"`
	}
	if err := json.Unmarshal(body, &sum); err != nil {
		t.Fatalf("summary decode: %v (%s)", err, body)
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

// T-PQ-08: summary on an empty catalog reports zero counts and null extremes.
func TestHTTP_ModelsSummaryEmpty(t *testing.T) {
	e, _ := startServer(t)
	cookies, _ := e.login(e.email, e.pw)
	r, body := e.doJSON(http.MethodGet, "/console/api/models/summary", nil, cookies, "")
	if r.StatusCode != http.StatusOK {
		t.Fatalf("summary status = %d %s", r.StatusCode, body)
	}
	var sum map[string]any
	if err := json.Unmarshal(body, &sum); err != nil {
		t.Fatal(err)
	}
	if sum["available_count"] != float64(0) || sum["non_budget_count"] != float64(0) ||
		sum["max_input_price"] != nil || sum["min_input_price"] != nil {
		t.Fatalf("empty summary = %v", sum)
	}
}
