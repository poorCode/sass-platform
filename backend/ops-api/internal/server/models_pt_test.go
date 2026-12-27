package server_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"testing"
)

// T-PQ-08: ops-api pt 倍率 over real HTTP — default 1.000000 on create, 0 =
// 不扣预算, explicit value on create/edit, negative/invalid 400
// validation_failed param pt_multiplier_micro, stale version 409 conflict,
// ops audit before/after carry pt_multiplier_micro, and catalog:version is
// incremented after the edit.
func TestHTTP_ModelPTMultiplier(t *testing.T) {
	e, _ := startServer(t)
	cookies, csrf := e.login()
	h := csrfHeaders(csrf)

	catalogVersion := func() int64 {
		raw, err := e.rds.GetCtx(t.Context(), "catalog:version")
		if err != nil || raw == "" {
			return 0
		}
		n, _ := strconv.ParseInt(raw, 10, 64)
		return n
	}

	// Create without pt_multiplier_micro → default 1_000_000.
	m := e.createModel(cookies, csrf, "pt-default-model", nil)
	if got := m["pt_multiplier_micro"]; got != float64(1000000) {
		t.Fatalf("created default pt_multiplier_micro = %v, want 1000000", got)
	}
	id := m["id"].(string)

	// GET detail carries the multiplier.
	resp := e.do(http.MethodGet, "/ops/api/models/"+id, nil, cookies, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get model status = %d", resp.StatusCode)
	}
	var detail map[string]any
	decodeJSON(t, resp, &detail)
	if detail["pt_multiplier_micro"] != float64(1000000) {
		t.Fatalf("detail pt_multiplier_micro = %v, want 1000000", detail["pt_multiplier_micro"])
	}

	// Create with explicit 0 → 不扣预算模型.
	zeroModel := e.createModel(cookies, csrf, "pt-free-model", map[string]any{"pt_multiplier_micro": 0})
	if zeroModel["pt_multiplier_micro"] != float64(0) {
		t.Fatalf("created 0 multiplier = %v, want 0", zeroModel["pt_multiplier_micro"])
	}

	// Create with negative → 400 validation_failed param pt_multiplier_micro.
	resp = e.do(http.MethodPost, "/ops/api/models", map[string]any{
		"model_name": "pt-neg-model", "provider": "p", "router_model_id": "r",
		"modalities": []string{"text"}, "context_window": 10, "max_output_tokens": 10,
		"pt_multiplier_micro": -1,
	}, cookies, h)
	if resp.StatusCode != http.StatusBadRequest {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("negative create status = %d %s", resp.StatusCode, b)
	}
	if code, param := errorFields(t, resp); code != "validation_failed" || param != "pt_multiplier_micro" {
		t.Fatalf("negative create code=%q param=%q", code, param)
	}

	// Create with a non-integer / wrong type (float, string number, non-numeric
	// string, bool, overflow) → 400 validation_failed param pt_multiplier_micro.
	for _, tc := range []struct {
		name string
		val  any
	}{
		{"float", 1.5},
		{"numeric string", "1"},
		{"string float", "1.5"},
		{"non-numeric string", "abc"},
		{"bool", true},
		{"overflow int64", json.Number("9223372036854775808")},
	} {
		t.Run("create "+tc.name, func(t *testing.T) {
			resp := e.do(http.MethodPost, "/ops/api/models", map[string]any{
				"model_name": "pt-bad-model", "provider": "p", "router_model_id": "r",
				"modalities": []string{"text"}, "context_window": 10, "max_output_tokens": 10,
				"pt_multiplier_micro": tc.val,
			}, cookies, h)
			if resp.StatusCode != http.StatusBadRequest {
				b, _ := io.ReadAll(resp.Body)
				t.Fatalf("create %s status = %d %s", tc.name, resp.StatusCode, b)
			}
			if code, param := errorFields(t, resp); code != "validation_failed" || param != "pt_multiplier_micro" {
				t.Fatalf("create %s code=%q param=%q, want validation_failed param pt_multiplier_micro", tc.name, code, param)
			}
		})
	}

	// PATCH with non-integer / wrong types → 400 validation_failed param
	// pt_multiplier_micro (same strict contract as create).
	for _, tc := range []struct {
		name string
		val  any
	}{
		{"float", 1.5},
		{"numeric string", "1"},
		{"string float", "1.5"},
		{"non-numeric string", "abc"},
		{"bool", true},
		{"overflow int64", json.Number("9223372036854775808")},
	} {
		t.Run("patch "+tc.name, func(t *testing.T) {
			resp := e.do(http.MethodPatch, "/ops/api/models/"+id, map[string]any{
				"pt_multiplier_micro": tc.val, "version": 1,
			}, cookies, h)
			if resp.StatusCode != http.StatusBadRequest {
				b, _ := io.ReadAll(resp.Body)
				t.Fatalf("patch %s status = %d %s", tc.name, resp.StatusCode, b)
			}
			if code, param := errorFields(t, resp); code != "validation_failed" || param != "pt_multiplier_micro" {
				t.Fatalf("patch %s code=%q param=%q, want validation_failed param pt_multiplier_micro", tc.name, code, param)
			}
		})
	}

	// PATCH negative → 400 validation_failed param pt_multiplier_micro.
	resp = e.do(http.MethodPatch, "/ops/api/models/"+id, map[string]any{
		"pt_multiplier_micro": -5, "version": 1,
	}, cookies, h)
	if resp.StatusCode != http.StatusBadRequest {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("negative patch status = %d %s", resp.StatusCode, b)
	}
	if code, param := errorFields(t, resp); code != "validation_failed" || param != "pt_multiplier_micro" {
		t.Fatalf("negative patch code=%q param=%q", code, param)
	}

	// PATCH multiplier 1_500_000 bumps version, writes audit and bumps catalog:version.
	beforeVersion := catalogVersion()
	resp = e.do(http.MethodPatch, "/ops/api/models/"+id, map[string]any{
		"pt_multiplier_micro": 1500000, "version": 1,
	}, cookies, h)
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("patch multiplier status = %d %s", resp.StatusCode, b)
	}
	var patched map[string]any
	decodeJSON(t, resp, &patched)
	if patched["pt_multiplier_micro"] != float64(1500000) || patched["version"] != float64(2) {
		t.Fatalf("patched = %v", patched)
	}
	if got := catalogVersion(); got != beforeVersion+1 {
		t.Fatalf("catalog:version after multiplier patch = %d, want %d", got, beforeVersion+1)
	}

	// Ops audit before/after contain pt_multiplier_micro.
	var beforeJSON, afterJSON string
	if err := e.db.QueryRow(`SELECT COALESCE(before::text,''), COALESCE(after::text,'')
		FROM ops_audit_events WHERE action = 'model.updated' AND target_id = $1
		ORDER BY created_at DESC LIMIT 1`, id).Scan(&beforeJSON, &afterJSON); err != nil {
		t.Fatalf("query model.updated audit: %v", err)
	}
	var before, after map[string]any
	if err := json.Unmarshal([]byte(beforeJSON), &before); err != nil {
		t.Fatalf("unmarshal before: %v", err)
	}
	if err := json.Unmarshal([]byte(afterJSON), &after); err != nil {
		t.Fatalf("unmarshal after: %v", err)
	}
	if before["pt_multiplier_micro"] != float64(1000000) || after["pt_multiplier_micro"] != float64(1500000) {
		t.Fatalf("audit before/after pt_multiplier_micro = %v / %v", before["pt_multiplier_micro"], after["pt_multiplier_micro"])
	}

	// Stale version → 409 conflict.
	resp = e.do(http.MethodPatch, "/ops/api/models/"+id, map[string]any{
		"pt_multiplier_micro": 0, "version": 1,
	}, cookies, h)
	if resp.StatusCode != http.StatusConflict || errorCode(t, resp) != "conflict" {
		t.Fatalf("stale multiplier patch status = %d", resp.StatusCode)
	}

	// PATCH to 0 (不扣预算模型) works.
	resp = e.do(http.MethodPatch, "/ops/api/models/"+id, map[string]any{
		"pt_multiplier_micro": 0, "version": 2,
	}, cookies, h)
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("patch to 0 status = %d %s", resp.StatusCode, b)
	}
	var zeroPatched map[string]any
	decodeJSON(t, resp, &zeroPatched)
	if zeroPatched["pt_multiplier_micro"] != float64(0) || zeroPatched["version"] != float64(3) {
		t.Fatalf("patched to 0 = %v", zeroPatched)
	}

	// List items carry pt_multiplier_micro.
	resp = e.do(http.MethodGet, "/ops/api/models?q=pt-", nil, cookies, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list models status = %d", resp.StatusCode)
	}
	var page struct {
		Items []map[string]any `json:"items"`
	}
	decodeJSON(t, resp, &page)
	if len(page.Items) != 2 {
		t.Fatalf("list pt- items = %d, want 2", len(page.Items))
	}
	for _, it := range page.Items {
		if _, ok := it["pt_multiplier_micro"]; !ok {
			t.Errorf("list item missing pt_multiplier_micro: %v", it)
		}
		if it["model_name"] == "pt-default-model" && it["pt_multiplier_micro"] != float64(0) {
			t.Errorf("pt-default-model multiplier = %v, want 0 after patch", it["pt_multiplier_micro"])
		}
	}
}
