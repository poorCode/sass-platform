package server_test

import (
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// T-OPS-03 / T-CAT-03: model creation (status fixed active), model_name
// immutability + global uniqueness, optimistic locking and the full lifecycle
// state machine including the 30-day retire notice.
func TestHTTP_ModelsLifecycleAndOptimisticLock(t *testing.T) {
	e, _ := startServer(t)
	cookies, csrf := e.login()
	h := csrfHeaders(csrf)

	// Create: status fixed to active, version 1, id mdl_ + ULID.
	m := e.createModel(cookies, csrf, "gpt-model-1", nil)
	id, _ := m["id"].(string)
	if !strings.HasPrefix(id, "mdl_") || m["status"] != "active" || m["version"].(float64) != 1 {
		t.Fatalf("created model = %v", m)
	}
	if m["model_name"] != "gpt-model-1" || m["router_model_id"] != "openai/gpt-model-1" {
		t.Fatalf("created model fields = %v", m)
	}

	// Required positive ints: context_window 0 → 400 validation_failed.
	resp := e.do(http.MethodPost, "/ops/api/models", map[string]any{
		"model_name": "bad-1", "provider": "p", "router_model_id": "r",
		"modalities": []string{"text"}, "context_window": 0, "max_output_tokens": 10,
	}, cookies, h)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("context_window 0 status = %d", resp.StatusCode)
	}
	if code, param := errorFields(t, resp); code != "validation_failed" || param != "context_window" {
		t.Fatalf("context_window 0 code=%q param=%q", code, param)
	}

	// Global uniqueness: duplicate model_name → 409 conflict.
	resp = e.do(http.MethodPost, "/ops/api/models", map[string]any{
		"model_name": "gpt-model-1", "provider": "p", "router_model_id": "r",
		"modalities": []string{"text"}, "context_window": 10, "max_output_tokens": 10,
	}, cookies, h)
	if resp.StatusCode != http.StatusConflict || errorCode(t, resp) != "conflict" {
		t.Fatalf("duplicate model_name status = %d", resp.StatusCode)
	}

	// PATCH with model_name → 400 validation_failed param model_name.
	resp = e.do(http.MethodPatch, "/ops/api/models/"+id, map[string]any{
		"model_name": "renamed", "version": 1,
	}, cookies, h)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("patch model_name status = %d", resp.StatusCode)
	}
	if code, param := errorFields(t, resp); code != "validation_failed" || param != "model_name" {
		t.Fatalf("patch model_name code=%q param=%q", code, param)
	}

	// PATCH with a stale version → 409 conflict.
	resp = e.do(http.MethodPatch, "/ops/api/models/"+id, map[string]any{
		"provider": "anthropic", "version": 99,
	}, cookies, h)
	if resp.StatusCode != http.StatusConflict || errorCode(t, resp) != "conflict" {
		t.Fatalf("stale patch status = %d", resp.StatusCode)
	}

	// Valid PATCH bumps version and updates fields.
	resp = e.do(http.MethodPatch, "/ops/api/models/"+id, map[string]any{
		"provider": "anthropic", "context_window": 64000, "version": 1,
	}, cookies, h)
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("patch status = %d %s", resp.StatusCode, b)
	}
	var patched map[string]any
	decodeJSON(t, resp, &patched)
	if patched["provider"] != "anthropic" || patched["context_window"].(float64) != 64000 || patched["version"].(float64) != 2 {
		t.Fatalf("patched = %v", patched)
	}
	if patched["model_name"] != "gpt-model-1" {
		t.Fatalf("model_name changed: %v", patched["model_name"])
	}
	v := int64(patched["version"].(float64))

	// Status machine: active → retired is illegal (409 invalid_state_transition).
	resp = e.do(http.MethodPost, "/ops/api/models/"+id+"/status", map[string]any{"status": "retired", "version": v}, cookies, h)
	if resp.StatusCode != http.StatusConflict || errorCode(t, resp) != "invalid_state_transition" {
		t.Fatalf("active→retired status = %d", resp.StatusCode)
	}
	// Stale version on status transition → 409 conflict.
	resp = e.do(http.MethodPost, "/ops/api/models/"+id+"/status", map[string]any{"status": "disabled", "version": v - 1}, cookies, h)
	if resp.StatusCode != http.StatusConflict || errorCode(t, resp) != "conflict" {
		t.Fatalf("stale status version = %d", resp.StatusCode)
	}

	setStatus := func(target string, version int64) map[string]any {
		t.Helper()
		r := e.do(http.MethodPost, "/ops/api/models/"+id+"/status", map[string]any{"status": target, "version": version}, cookies, h)
		if r.StatusCode != http.StatusOK {
			b, _ := io.ReadAll(r.Body)
			t.Fatalf("→%s status = %d %s", target, r.StatusCode, b)
		}
		var out map[string]any
		decodeJSON(t, r, &out)
		return out
	}

	// active → disabled → active.
	cur := setStatus("disabled", v)
	v = int64(cur["version"].(float64))
	cur = setStatus("active", v)
	v = int64(cur["version"].(float64))

	// active → deprecated records deprecated_at.
	cur = setStatus("deprecated", v)
	v = int64(cur["version"].(float64))
	if cur["status"] != "deprecated" || cur["deprecated_at"] == nil {
		t.Fatalf("deprecated model = %v", cur)
	}
	// Immediate → retired is retire_too_early (30-day notice).
	resp = e.do(http.MethodPost, "/ops/api/models/"+id+"/status", map[string]any{"status": "retired", "version": v}, cookies, h)
	if resp.StatusCode != http.StatusConflict || errorCode(t, resp) != "retire_too_early" {
		t.Fatalf("early retire status = %d", resp.StatusCode)
	}
	// Back to active clears deprecated_at (deprecated → active), then back to
	// deprecated starts a fresh notice window.
	cur = setStatus("active", v)
	v = int64(cur["version"].(float64))
	if cur["deprecated_at"] != nil {
		t.Fatalf("deprecated_at not cleared on restore: %v", cur["deprecated_at"])
	}
	cur = setStatus("deprecated", v)
	v = int64(cur["version"].(float64))

	// Advance the fake clock by 30 days: retired is now allowed. The old
	// session (absolute 8h) has expired, so login again first.
	e.clk.Advance(30 * 24 * time.Hour)
	cookies, csrf = e.login()
	h = csrfHeaders(csrf)
	cur = setStatus("retired", v)
	v = int64(cur["version"].(float64))
	if cur["status"] != "retired" {
		t.Fatalf("retired model = %v", cur)
	}
	// retired is terminal: retired → active and retired → disabled illegal.
	for _, target := range []string{"active", "disabled", "deprecated"} {
		resp := e.do(http.MethodPost, "/ops/api/models/"+id+"/status", map[string]any{"status": target, "version": v}, cookies, h)
		if resp.StatusCode != http.StatusConflict || errorCode(t, resp) != "invalid_state_transition" {
			t.Fatalf("retired→%s status = %d", target, resp.StatusCode)
		}
	}
	// Unknown model → 404 not_found.
	resp = e.do(http.MethodGet, "/ops/api/models/mdl_missing", nil, cookies, nil)
	if resp.StatusCode != http.StatusNotFound || errorCode(t, resp) != "not_found" {
		t.Fatalf("missing model status = %d", resp.StatusCode)
	}
	_ = resp.Body.Close()
}

// T-OPS-03: GET /models lists all statuses with status filter, q search and
// cursor pagination, carrying the currently effective price.
func TestHTTP_ListModelsFilterSearchAndCursor(t *testing.T) {
	e, _ := startServer(t)
	cookies, csrf := e.login()

	e.createModel(cookies, csrf, "alpha-model", nil)
	e.createModel(cookies, csrf, "beta-model", nil)
	e.createModel(cookies, csrf, "gamma-embed", map[string]any{"modalities": []string{"embeddings"}})
	// Disable beta-model so the status filter has something to match.
	var id string
	if err := e.db.QueryRow(`SELECT id FROM models WHERE model_name = 'beta-model'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	resp := e.do(http.MethodPost, "/ops/api/models/"+id+"/status", map[string]any{"status": "disabled", "version": 1}, cookies, csrfHeaders(csrf))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("disable beta-model status = %d", resp.StatusCode)
	}
	_ = resp.Body.Close()

	// All statuses, default limit, ordered created_at DESC.
	resp = e.do(http.MethodGet, "/ops/api/models", nil, cookies, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list models status = %d", resp.StatusCode)
	}
	var page struct {
		Items      []map[string]any `json:"items"`
		NextCursor *string          `json:"next_cursor"`
	}
	decodeJSON(t, resp, &page)
	if len(page.Items) != 3 || page.NextCursor != nil {
		t.Fatalf("list models = %d items next=%v", len(page.Items), page.NextCursor)
	}
	// Every model carries id/model_name/status/version; current_price is
	// omitted until a price version exists.
	for _, it := range page.Items {
		if it["id"] == "" || it["model_name"] == "" || it["status"] == "" || it["version"] == nil {
			t.Errorf("list item missing core fields: %v", it)
		}
		if it["model_name"] == "beta-model" && it["status"] != "disabled" {
			t.Errorf("beta-model status = %v", it["status"])
		}
	}

	// status filter.
	resp = e.do(http.MethodGet, "/ops/api/models?status=disabled", nil, cookies, nil)
	decodeJSON(t, resp, &page)
	if len(page.Items) != 1 || page.Items[0]["model_name"] != "beta-model" {
		t.Fatalf("status filter items = %v", page.Items)
	}
	// q substring search on model_name.
	resp = e.do(http.MethodGet, "/ops/api/models?q=emb", nil, cookies, nil)
	decodeJSON(t, resp, &page)
	if len(page.Items) != 1 || page.Items[0]["model_name"] != "gamma-embed" {
		t.Fatalf("q search items = %v", page.Items)
	}
	// Invalid status → 400 validation_failed param status.
	resp = e.do(http.MethodGet, "/ops/api/models?status=bogus", nil, cookies, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid status filter = %d", resp.StatusCode)
	}
	if code, param := errorFields(t, resp); code != "validation_failed" || param != "status" {
		t.Fatalf("invalid status filter code=%q param=%q", code, param)
	}

	// Cursor pagination: limit=2 yields 2 items + next_cursor, the next page
	// carries the remaining item.
	resp = e.do(http.MethodGet, "/ops/api/models?limit=2", nil, cookies, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("paged list status = %d", resp.StatusCode)
	}
	decodeJSON(t, resp, &page)
	if len(page.Items) != 2 || page.NextCursor == nil {
		t.Fatalf("page 1 = %d items next=%v", len(page.Items), page.NextCursor)
	}
	firstPageNames := []string{page.Items[0]["model_name"].(string), page.Items[1]["model_name"].(string)}
	resp = e.do(http.MethodGet, "/ops/api/models?limit=2&cursor="+*page.NextCursor, nil, cookies, nil)
	decodeJSON(t, resp, &page)
	if len(page.Items) != 1 || page.NextCursor != nil {
		t.Fatalf("page 2 = %d items next=%v", len(page.Items), page.NextCursor)
	}
	all := append(firstPageNames, page.Items[0]["model_name"].(string))
	sort.Strings(all)
	if strings.Join(all, ",") != "alpha-model,beta-model,gamma-embed" {
		t.Fatalf("paginated models = %v", all)
	}
	// Invalid cursor → 400 validation_failed param cursor.
	resp = e.do(http.MethodGet, "/ops/api/models?cursor=not-a-cursor", nil, cookies, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad cursor status = %d", resp.StatusCode)
	}
	if code, param := errorFields(t, resp); code != "validation_failed" || param != "cursor" {
		t.Fatalf("bad cursor code=%q param=%q", code, param)
	}
	// Invalid limit → 400 validation_failed param limit.
	resp = e.do(http.MethodGet, "/ops/api/models?limit=101", nil, cookies, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("limit 101 status = %d", resp.StatusCode)
	}
	if code, param := errorFields(t, resp); code != "validation_failed" || param != "limit" {
		t.Fatalf("limit 101 code=%q param=%q", code, param)
	}
}

// T-OPS-04 / T-CAT-02: append-only price versions with half-open intervals,
// duplicate effective_from 409 conflict, past backfill and future versions,
// integer micro-units non-negative, nullable cache_write/reasoning prices.
func TestHTTP_ModelPricesHalfOpenIntervals(t *testing.T) {
	e, _ := startServer(t)
	cookies, csrf := e.login()
	h := csrfHeaders(csrf)

	m := e.createModel(cookies, csrf, "price-model", nil)
	id := m["id"].(string)

	addPrice := func(body map[string]any) (*http.Response, map[string]any) {
		t.Helper()
		r := e.do(http.MethodPost, "/ops/api/models/"+id+"/prices", body, cookies, h)
		if r.StatusCode != http.StatusOK && r.StatusCode != http.StatusCreated {
			return r, nil
		}
		var out map[string]any
		decodeJSON(t, r, &out)
		return r, out
	}

	// First version: open-ended interval, nullable cache_write/reasoning.
	_, p1 := addPrice(map[string]any{
		"input_price": 1000000, "output_price": 2000000, "cache_read_price": 250000,
		"effective_from": "2026-03-01T00:00:00Z",
	})
	if p1 == nil || !strings.HasPrefix(p1["id"].(string), "mpx_") {
		t.Fatalf("first price = %v", p1)
	}
	if p1["effective_to"] != nil {
		t.Fatalf("first price effective_to = %v, want null", p1["effective_to"])
	}
	if p1["cache_write_price"] != nil || p1["reasoning_price"] != nil {
		t.Fatalf("nullable prices not null: %v", p1)
	}

	// Future version: new row closes at future from, previous row closes at the
	// new row's effective_from.
	_, p2 := addPrice(map[string]any{
		"input_price": 1500000, "output_price": 3000000,
		"cache_write_price": 100, "reasoning_price": 200,
		"effective_from": "2026-06-01T00:00:00Z",
	})
	if p2 == nil || p2["effective_to"] != nil {
		t.Fatalf("future price = %v", p2)
	}
	if p2["cache_write_price"].(float64) != 100 || p2["reasoning_price"].(float64) != 200 {
		t.Fatalf("nullable prices = %v", p2)
	}

	// Past backfill: new earliest version; its effective_to = 2026-03-01, and
	// the 2026-03-01 version stays closed at 2026-06-01.
	_, p3 := addPrice(map[string]any{
		"input_price": 500000, "output_price": 1000000,
		"effective_from": "2026-01-01T00:00:00Z",
	})
	if p3 == nil {
		t.Fatal("backfill price failed")
	}
	if p3["effective_to"] != "2026-03-01T00:00:00Z" {
		t.Fatalf("backfill effective_to = %v", p3["effective_to"])
	}

	// Duplicate effective_from → 409 conflict.
	resp, _ := addPrice(map[string]any{
		"input_price": 1, "output_price": 1, "effective_from": "2026-03-01T00:00:00Z",
	})
	if resp.StatusCode != http.StatusConflict || errorCode(t, resp) != "conflict" {
		t.Fatalf("duplicate effective_from status = %d", resp.StatusCode)
	}
	// Negative amount → 400 validation_failed.
	resp, _ = addPrice(map[string]any{
		"input_price": -1, "output_price": 1, "effective_from": "2027-01-01T00:00:00Z",
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("negative price status = %d", resp.StatusCode)
	}
	if code, param := errorFields(t, resp); code != "validation_failed" || param != "input_price" {
		t.Fatalf("negative price code=%q param=%q", code, param)
	}
	// Bad effective_from → 400 validation_failed param effective_from.
	resp, _ = addPrice(map[string]any{
		"input_price": 1, "output_price": 1, "effective_from": "not-a-date",
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad effective_from status = %d", resp.StatusCode)
	}
	if code, param := errorFields(t, resp); code != "validation_failed" || param != "effective_from" {
		t.Fatalf("bad effective_from code=%q param=%q", code, param)
	}

	// GET /models/:id/prices: ascending, linked half-open intervals.
	resp = e.do(http.MethodGet, "/ops/api/models/"+id+"/prices", nil, cookies, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list prices status = %d", resp.StatusCode)
	}
	var prices struct {
		Items      []map[string]any `json:"items"`
		NextCursor *string          `json:"next_cursor"`
	}
	decodeJSON(t, resp, &prices)
	if len(prices.Items) != 3 || prices.NextCursor != nil {
		t.Fatalf("prices = %d items", len(prices.Items))
	}
	wantFrom := []string{"2026-01-01T00:00:00Z", "2026-03-01T00:00:00Z", "2026-06-01T00:00:00Z"}
	wantTo := []any{"2026-03-01T00:00:00Z", "2026-06-01T00:00:00Z", nil}
	for i, p := range prices.Items {
		if p["effective_from"] != wantFrom[i] || p["effective_to"] != wantTo[i] {
			t.Errorf("price %d interval = [%v, %v), want [%v, %v)", i, p["effective_from"], p["effective_to"], wantFrom[i], wantTo[i])
		}
	}
	if prices.Items[0]["input_price"].(float64) != 500000 || prices.Items[1]["input_price"].(float64) != 1000000 {
		t.Errorf("price amounts = %v / %v", prices.Items[0]["input_price"], prices.Items[1]["input_price"])
	}

	// GET /models/:id includes all price versions ascending.
	resp = e.do(http.MethodGet, "/ops/api/models/"+id, nil, cookies, nil)
	var detail struct {
		Prices []map[string]any `json:"prices"`
	}
	decodeJSON(t, resp, &detail)
	if len(detail.Prices) != 3 {
		t.Fatalf("detail prices = %d, want 3", len(detail.Prices))
	}

	// Price history: the currently effective price is the open-ended
	// 2026-06-01 version (the clock is the real current time, after 2026-06).
	resp = e.do(http.MethodGet, "/ops/api/models/"+id, nil, cookies, nil)
	var cur struct {
		CurrentPrice *map[string]any `json:"current_price"`
	}
	decodeJSON(t, resp, &cur)
	if cur.CurrentPrice == nil || (*cur.CurrentPrice)["effective_from"] != "2026-06-01T00:00:00Z" {
		t.Fatalf("detail current_price = %v, want the 2026-06-01 version", cur.CurrentPrice)
	}

	// Missing model → 404 for prices endpoints.
	resp = e.do(http.MethodGet, "/ops/api/models/mdl_missing/prices", nil, cookies, nil)
	if resp.StatusCode != http.StatusNotFound || errorCode(t, resp) != "not_found" {
		t.Fatalf("missing model prices status = %d", resp.StatusCode)
	}
	resp = e.do(http.MethodPost, "/ops/api/models/mdl_missing/prices", map[string]any{
		"input_price": 1, "output_price": 1, "effective_from": "2026-01-01T00:00:00Z",
	}, cookies, h)
	if resp.StatusCode != http.StatusNotFound || errorCode(t, resp) != "not_found" {
		t.Fatalf("missing model add price status = %d", resp.StatusCode)
	}
}

// T-OPS-05 / T-CAT-02: every catalog/price write commits → INCR catalog:version.
// The catalog version key is a global Redis counter; read before and after.
func TestHTTP_CatalogVersionIncrementedOnWrites(t *testing.T) {
	e, _ := startServer(t)
	cookies, csrf := e.login()
	h := csrfHeaders(csrf)

	getVersion := func() int64 {
		raw, err := e.rds.GetCtx(t.Context(), "catalog:version")
		if err != nil || raw == "" {
			return 0
		}
		n, _ := strconv.ParseInt(raw, 10, 64)
		return n
	}
	before := getVersion()

	m := e.createModel(cookies, csrf, "bump-model", nil)
	afterCreate := getVersion()
	if afterCreate != before+1 {
		t.Errorf("catalog:version after create = %d, want %d", afterCreate, before+1)
	}
	id := m["id"].(string)

	resp := e.do(http.MethodPatch, "/ops/api/models/"+id, map[string]any{"provider": "p2", "version": 1}, cookies, h)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch status = %d", resp.StatusCode)
	}
	_ = resp.Body.Close()
	if got := getVersion(); got != afterCreate+1 {
		t.Errorf("catalog:version after patch = %d, want %d", got, afterCreate+1)
	}

	resp = e.do(http.MethodPost, "/ops/api/models/"+id+"/prices", map[string]any{
		"input_price": 1, "output_price": 1, "effective_from": "2026-01-01T00:00:00Z",
	}, cookies, h)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("add price status = %d", resp.StatusCode)
	}
	_ = resp.Body.Close()
	if got := getVersion(); got != afterCreate+2 {
		t.Errorf("catalog:version after price = %d, want %d", got, afterCreate+2)
	}

	resp = e.do(http.MethodPost, "/ops/api/models/"+id+"/status", map[string]any{"status": "disabled", "version": 2}, cookies, h)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status status = %d", resp.StatusCode)
	}
	_ = resp.Body.Close()
	if got := getVersion(); got != afterCreate+3 {
		t.Errorf("catalog:version after status = %d, want %d", got, afterCreate+3)
	}
}
