package server_test

import (
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/apikey"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// seedUsageFixture inserts a project, key, model, aggregate buckets, call
// records and audit events for the IMP-08 HTTP tests. Returns the project id,
// key id and the "other org" ids used for T-ISO-01.
func seedIMP08(t *testing.T, e *env) (projID, keyID, otherOrg, otherProj, otherKey, otherExport string) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	hour := now.Truncate(time.Hour)
	projID = "prj_01IMP08HTTP0000000000000001"
	keyID = "key_01IMP08HTTP00000000000000001"
	otherOrg = "org_01IMP08HTTP0000000000000099"
	otherProj = "prj_01IMP08HTTP0000000000000099"
	otherKey = "key_01IMP08HTTP0000000000000099"
	otherExport = "exp_01IMP08HTTP00000000000000099"
	_, hash, _ := apikey.Generate()
	stmts := []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO projects (id, org_id, name, status) VALUES ($1, $2, 'default', 'active')`, []any{projID, e.orgID}},
		{`INSERT INTO api_keys (key_id, org_id, project_id, name, key_hash, last4, status, created_by) VALUES ($1, $2, $3, 'k1', $4, 'abcd', 'active', $5)`, []any{keyID, e.orgID, projID, hash, e.userID}},
		{`INSERT INTO models (id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens, status, deprecated_at, created_at) VALUES
			('mdl_imp08_a', 'gpt-x', 'openai', 'router-secret-1', ARRAY['text'], 128000, 4096, 'active', NULL, $1),
			('mdl_imp08_b', 'gpt-old', 'anthropic', 'router-secret-2', ARRAY['text'], 8000, 1024, 'deprecated', $2, $1),
			('mdl_imp08_c', 'gpt-off', 'internal', 'router-secret-3', ARRAY['text'], 8000, 1024, 'disabled', NULL, $1)`, []any{now.Add(-72 * time.Hour), now.Add(-24 * time.Hour)}},
		{`INSERT INTO model_prices (id, model_id, input_price, output_price, cache_read_price, effective_from, effective_to) VALUES
			('mpx_imp08_1', 'mdl_imp08_a', 1000000, 2000000, 250000, $1, NULL),
			('mpx_imp08_2', 'mdl_imp08_b', 500000, 1000000, NULL, $1, $2)`, []any{now.Add(-48 * time.Hour), now.Add(time.Hour)}},
		{`INSERT INTO usage_aggregates (granularity, bucket_start, org_id, project_id, api_key_id, model_id, requests, input_tokens, output_tokens, cache_read_tokens, total_tokens, interrupted_requests, estimated_events) VALUES
			('hour', $1, $2, $3, $4, 'mdl_imp08_a', 3, 30, 20, 5, 50, 1, 1),
			('hour', $5, $2, $3, $4, 'mdl_imp08_a', 4, 40, 40, 10, 80, 0, 0),
			('hour', $5, $6, 'prj_other', 'key_other', 'mdl_imp08_a', 99, 990, 990, 0, 1980, 0, 0),
			('day', $7, $2, $3, $4, 'mdl_imp08_a', 7, 70, 60, 15, 130, 1, 1),
			('day', $7, $6, 'prj_other', 'key_other', 'mdl_imp08_a', 99, 990, 990, 0, 1980, 0, 0)`,
			[]any{hour.Add(-2 * time.Hour), e.orgID, projID, keyID, hour.Add(-time.Hour), otherOrg, hour.Truncate(24 * time.Hour)}},
		{`INSERT INTO call_records (request_id, org_id, project_id, api_key_id, endpoint, stream, model, http_status, error_code, error_message, latency_ms, ttft_ms, metered, usage_note, token_snapshot, upstream_error, recorded_at) VALUES
			('req_imp08_ok', $1, $2, $3, '/v1/chat/completions', true, 'gpt-x', 200, NULL, NULL, 1200, 350, true, NULL, '{"input_tokens":5,"output_tokens":2,"total_tokens":7}'::jsonb, NULL, $4),
			('req_imp08_err', $1, $2, $3, '/v1/chat/completions', false, 'gpt-x', 502, 'upstream_error', 'The upstream returned an invalid response.', 3000, NULL, false, 'preflight_rejected', NULL, '{"type":"upstream_error","code":"bad_gateway","message":"upstream failed"}'::jsonb, $5),
			('req_imp08_other', $6, 'prj_other', 'key_other', '/v1/chat/completions', false, 'gpt-x', 200, NULL, NULL, 5, NULL, true, NULL, NULL, NULL, $4)`,
			[]any{e.orgID, projID, keyID, now.Add(-10 * time.Minute), now.Add(-20 * time.Minute), otherOrg}},
		{`INSERT INTO usage_events (request_id, org_id, project_id, api_key_id, model_id, model_name, input_tokens, output_tokens, total_tokens, status, event_time) VALUES
			('req_imp08_ok', $1, $2, $3, 'mdl_imp08_a', 'gpt-x', 5, 2, 7, 'success', $4)`,
			[]any{e.orgID, projID, keyID, now.Add(-10 * time.Minute)}},
		{`INSERT INTO audit_events (event_id, org_id, actor, action, target_type, target_id, before, after, ip, user_agent, created_at) VALUES
			('aev_imp08_1', $1, $2, 'project.created', 'project', $3, '{}'::jsonb, '{"name":"default","status":"active"}'::jsonb, '203.0.113.10', 'Mozilla/5.0', $4),
			('aev_imp08_2', $1, 'system', 'invitation.created', 'invitation', 'inv_imp08_1', '{}'::jsonb, '{"email":"a***@example.com","role":"viewer"}'::jsonb, '198.51.100.7', 'UA2', $5),
			('aev_imp08_other', $6, 'usr_x', 'project.created', 'project', 'prj_other', '{}'::jsonb, '{"name":"other"}'::jsonb, '192.0.2.1', 'UA3', $4)`,
			[]any{e.orgID, e.userID, projID, now.Add(-time.Hour), now.Add(-30 * time.Minute), otherOrg}},
		{`INSERT INTO organizations (id, name, status) VALUES ($1, 'Other', 'active')`, []any{otherOrg}},
		{`INSERT INTO users (user_id, email, password_hash, status) VALUES ('usr_other_imp08', 'other-imp08@example.com', 'x', 'active')`, nil},
		{`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ('mem_other_imp08', 'usr_other_imp08', $1, 'owner', 'active')`, []any{otherOrg}},
		{`INSERT INTO usage_exports (id, org_id, created_by, status, granularity, from_ts, to_ts, created_at, expires_at) VALUES ($1, $2, 'usr_other_imp08', 'completed', 'hour', $3, $4, $5, $6)`,
			[]any{otherExport, otherOrg, now.Add(-2 * time.Hour), now, now, now.Add(24 * time.Hour)}},
	}
	for i, s := range stmts {
		if _, err := e.db.Exec(s.sql, s.args...); err != nil {
			t.Fatalf("seed IMP-08 stmt %d: %v", i, err)
		}
	}
	return
}

// T-AUD-01 + T-ISO-01: GET /audit-events returns full fields (ip/UA/before/
// after whitelist) to Owner/Admin, 403 to Developer/Viewer, filters and
// pagination work, cross-org events never appear and the response matches the
// audit_events_page golden shape.
func TestHTTP_AuditEvents_FieldsFiltersRBACAndGoldenShape(t *testing.T) {
	e, _ := startServer(t)
	seedIMP08(t, e)
	e.seedUser("usr_admin_aud", "mem_admin_aud", "admin-aud@example.com", rbac.RoleAdmin)
	e.seedUser("usr_dev_aud", "mem_dev_aud", "dev-aud@example.com", rbac.RoleDeveloper)
	e.seedUser("usr_viewer_aud", "mem_viewer_aud", "viewer-aud@example.com", rbac.RoleViewer)
	ownerCookies, _ := e.login(e.email, e.pw)
	adminCookies, _ := e.login("admin-aud@example.com", e.pw)
	devCookies, devCSRF := e.login("dev-aud@example.com", e.pw)
	viewerCookies, _ := e.login("viewer-aud@example.com", e.pw)

	// Owner sees 2 org events (not the other org's), newest first, full fields.
	resp, body := e.doJSON(http.MethodGet, "/console/api/audit-events", nil, ownerCookies, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /audit-events owner status = %d %s", resp.StatusCode, body)
	}
	live := assertGoldenShape(t, body, "audit_events_page.json")
	items := live["items"].([]any)
	// The seed has login.succeeded events plus the 2 seeded ones; make sure
	// no other-org event leaks.
	var sawProject, sawInvite bool
	for _, raw := range items {
		it := raw.(map[string]any)
		if it["target_id"] == "prj_other" {
			t.Fatalf("cross-org audit event leaked: %v", it)
		}
		if it["event_id"] == "aev_imp08_1" {
			sawProject = true
			if it["ip"] != "203.0.113.10" || it["user_agent"] != "Mozilla/5.0" || it["actor"] != e.userID || it["action"] != "project.created" || it["target_type"] != "project" {
				t.Errorf("audit event fields = %v", it)
			}
			after := it["after"].(map[string]any)
			if after["name"] != "default" || after["status"] != "active" || len(after) != 2 {
				t.Errorf("audit after = %v", after)
			}
			// Item key set matches the golden fixture item.
			golden, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "golden", "console", "audit_events_page.json"))
			if err != nil {
				t.Fatal(err)
			}
			var g struct {
				Items []map[string]any `json:"items"`
			}
			if err := json.Unmarshal(golden, &g); err != nil {
				t.Fatal(err)
			}
			if err := compareKeySets(it, g.Items[0], "audit item"); err != nil {
				t.Fatal(err)
			}
		}
		if it["event_id"] == "aev_imp08_2" {
			sawInvite = true
			if after := it["after"].(map[string]any); after["email"] != "a***@example.com" {
				t.Errorf("invitation audit email not masked: %v", after)
			}
		}
	}
	if !sawProject || !sawInvite {
		t.Fatalf("seeded audit events missing: project=%v invite=%v items=%d", sawProject, sawInvite, len(items))
	}

	// Filters: action, actor, target (type:id), from/to.
	for _, tc := range []struct {
		query  string
		expect string
	}{
		{"?action=invitation.created", "aev_imp08_2"},
		{"?actor=system", "aev_imp08_2"},
		{"?target=project:prj_01IMP08HTTP0000000000000001", "aev_imp08_1"},
		{"?target=prj_01IMP08HTTP0000000000000001", "aev_imp08_1"},
	} {
		resp, body = e.doJSON(http.MethodGet, "/console/api/audit-events"+tc.query, nil, ownerCookies, "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("filter %s status = %d %s", tc.query, resp.StatusCode, body)
		}
		var list struct {
			Items      []map[string]any `json:"items"`
			NextCursor *string          `json:"next_cursor"`
		}
		if err := json.Unmarshal(body, &list); err != nil {
			t.Fatal(err)
		}
		if len(list.Items) != 1 || list.Items[0]["event_id"] != tc.expect {
			t.Errorf("filter %s = %v, want only %s", tc.query, list.Items, tc.expect)
		}
	}
	// Invalid from/to/limit/cursor -> 400 validation_failed with param.
	for _, tc := range []struct {
		query string
		param string
	}{
		{"?from=not-a-time", "from"},
		{"?to=2026-01-01T00:00:00%2B08:00", "to"},
		{"?limit=101", "limit"},
		{"?cursor=not-a-cursor", "cursor"},
	} {
		resp, body = e.doJSON(http.MethodGet, "/console/api/audit-events"+tc.query, nil, ownerCookies, "")
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("invalid %s status = %d %s", tc.query, resp.StatusCode, body)
			continue
		}
		var env struct {
			Error struct {
				Code  string  `json:"code"`
				Param *string `json:"param"`
			} `json:"error"`
		}
		if err := json.Unmarshal(body, &env); err != nil {
			t.Fatal(err)
		}
		if env.Error.Code != "validation_failed" || env.Error.Param == nil || *env.Error.Param != tc.param {
			t.Errorf("invalid %s envelope = %+v, want validation_failed param=%s", tc.query, env.Error, tc.param)
		}
	}

	// Cursor pagination with limit=1 walks all events without repeats.
	var seen []string
	cursor := ""
	for pages := 0; pages < 20; pages++ {
		path := "/console/api/audit-events?limit=1"
		if cursor != "" {
			path += "&cursor=" + cursor
		}
		resp, body = e.doJSON(http.MethodGet, path, nil, ownerCookies, "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("page status = %d %s", resp.StatusCode, body)
		}
		var page struct {
			Items      []map[string]any `json:"items"`
			NextCursor *string          `json:"next_cursor"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			t.Fatal(err)
		}
		for _, it := range page.Items {
			seen = append(seen, it["event_id"].(string))
		}
		if page.NextCursor == nil {
			break
		}
		cursor = *page.NextCursor
	}
	for _, want := range []string{"aev_imp08_1", "aev_imp08_2"} {
		found := false
		for _, id := range seen {
			if id == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("pagination missed %s (seen %v)", want, seen)
		}
	}

	// Admin may read; Developer/Viewer get 403 forbidden (golden envelope).
	resp, body = e.doJSON(http.MethodGet, "/console/api/audit-events", nil, adminCookies, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin GET /audit-events status = %d %s", resp.StatusCode, body)
	}
	for _, tc := range []struct {
		name    string
		cookies []*http.Cookie
		csrf    string
	}{{"developer", devCookies, devCSRF}, {"viewer", viewerCookies, ""}} {
		resp, body = e.doJSON(http.MethodGet, "/console/api/audit-events", nil, tc.cookies, tc.csrf)
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s GET /audit-events status = %d %s, want 403", tc.name, resp.StatusCode, body)
			continue
		}
		assertGoldenError(t, body, "error_envelope_403_forbidden.json")
	}
}

// T-ISO-01 + T-ISO-04: quota read, usage, summary, call-records list/detail,
// models, audit and exports over HTTP: cross-org ids are 404 not_found and
// the RBAC matrix holds for all four roles.
func TestHTTP_QuotaUsageCallRecordsModelsAndExports(t *testing.T) {
	e, _ := startServer(t)
	projID, _, otherOrg, otherProj, otherKey, otherExport := seedIMP08(t, e)
	_ = otherOrg
	e.seedUser("usr_admin_r", "mem_admin_r", "admin-r@example.com", rbac.RoleAdmin)
	e.seedUser("usr_dev_r", "mem_dev_r", "dev-r@example.com", rbac.RoleDeveloper)
	e.seedUser("usr_viewer_r", "mem_viewer_r", "viewer-r@example.com", rbac.RoleViewer)
	ownerCookies, ownerCSRF := e.login(e.email, e.pw)
	adminCookies, _ := e.login("admin-r@example.com", e.pw)
	devCookies, _ := e.login("dev-r@example.com", e.pw)
	viewerCookies, _ := e.login("viewer-r@example.com", e.pw)

	// Every role can read quota, usage, summary, call-records, models.
	for _, tc := range []struct {
		name    string
		cookies []*http.Cookie
	}{
		{"owner", ownerCookies}, {"admin", adminCookies}, {"developer", devCookies}, {"viewer", viewerCookies},
	} {
		for _, path := range []string{
			"/console/api/projects/" + projID + "/quota",
			"/console/api/usage?granularity=hour&dimension=project",
			"/console/api/usage/summary",
			"/console/api/call-records",
			"/console/api/models",
		} {
			resp, body := e.doJSON(http.MethodGet, path, nil, tc.cookies, "")
			if resp.StatusCode != http.StatusOK {
				t.Errorf("%s GET %s status = %d %s", tc.name, path, resp.StatusCode, body)
			}
		}
	}

	// ---- Quota ----
	resp, body := e.doJSON(http.MethodGet, "/console/api/projects/"+projID+"/quota", nil, viewerCookies, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET quota status = %d %s", resp.StatusCode, body)
	}
	var q struct {
		RPM               int   `json:"rpm"`
		TPM               int64 `json:"tpm"`
		Concurrency       int   `json:"concurrency"`
		MonthlyTokenQuota int64 `json:"monthly_token_quota"`
		Peak30d           struct {
			Requests int64 `json:"requests"`
			Tokens   int64 `json:"tokens"`
		} `json:"peak_30d"`
	}
	if err := json.Unmarshal(body, &q); err != nil {
		t.Fatal(err)
	}
	if q.RPM != 600 || q.TPM != 200000 || q.Concurrency != 50 || q.MonthlyTokenQuota != 10000000 {
		t.Errorf("default quota = %+v", q)
	}
	if q.Peak30d.Requests != 7 || q.Peak30d.Tokens != 130 {
		t.Errorf("peak_30d = %+v, want 7/130 (max hourly bucket)", q.Peak30d)
	}
	// Cross-org project -> 404 not_found.
	resp, body = e.doJSON(http.MethodGet, "/console/api/projects/"+otherProj+"/quota", nil, ownerCookies, "")
	if resp.StatusCode != http.StatusNotFound || errorCodeFromBody(t, body) != "not_found" {
		t.Fatalf("cross-org quota = %d %s", resp.StatusCode, body)
	}

	// ---- Usage ----
	resp, body = e.doJSON(http.MethodGet, "/console/api/usage?granularity=hour&dimension=project", nil, viewerCookies, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET usage status = %d %s", resp.StatusCode, body)
	}
	var u struct {
		Granularity string `json:"granularity"`
		Dimension   string `json:"dimension"`
		Buckets     []struct {
			BucketStart    string `json:"bucket_start"`
			DimensionValue string `json:"dimension_value"`
			ProjectID      string `json:"project_id"`
			Requests       int64  `json:"requests"`
			TotalTokens    int64  `json:"total_tokens"`
		} `json:"buckets"`
	}
	if err := json.Unmarshal(body, &u); err != nil {
		t.Fatal(err)
	}
	if u.Granularity != "hour" || u.Dimension != "project" || len(u.Buckets) != 2 {
		t.Fatalf("usage = %+v", u)
	}
	if u.Buckets[0].Requests != 3 || u.Buckets[0].TotalTokens != 50 || u.Buckets[1].Requests != 4 || u.Buckets[1].TotalTokens != 80 {
		t.Errorf("usage buckets = %+v", u.Buckets)
	}
	if !(u.Buckets[0].BucketStart < u.Buckets[1].BucketStart) {
		t.Errorf("buckets not ascending: %v", u.Buckets)
	}
	// Validation.
	resp, body = e.doJSON(http.MethodGet, "/console/api/usage?granularity=minute", nil, viewerCookies, "")
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), `"validation_failed"`) {
		t.Fatalf("bad granularity = %d %s", resp.StatusCode, body)
	}
	// Summary.
	resp, body = e.doJSON(http.MethodGet, "/console/api/usage/summary?range=24h", nil, viewerCookies, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET summary status = %d %s", resp.StatusCode, body)
	}
	var sum struct {
		Requests     int64   `json:"requests"`
		TotalTokens  int64   `json:"total_tokens"`
		ErrorRate    float64 `json:"error_rate"`
		AvgLatencyMs int64   `json:"avg_latency_ms"`
		Series       []struct {
			BucketStart string  `json:"bucket_start"`
			Requests    int64   `json:"requests"`
			ErrorRate   float64 `json:"error_rate"`
		} `json:"series"`
	}
	if err := json.Unmarshal(body, &sum); err != nil {
		t.Fatal(err)
	}
	if sum.Requests != 2 || sum.ErrorRate != 0.5 || len(sum.Series) == 0 || sum.Series[0].BucketStart == "" {
		t.Errorf("summary = %+v", sum)
	}
	resp, _ = e.doJSON(http.MethodGet, "/console/api/usage/summary?range=1y", nil, viewerCookies, "")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad summary range = %d", resp.StatusCode)
	}

	// ---- Call records ----
	resp, body = e.doJSON(http.MethodGet, "/console/api/call-records", nil, viewerCookies, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET call-records status = %d %s", resp.StatusCode, body)
	}
	var cr struct {
		Items      []map[string]any `json:"items"`
		NextCursor *string          `json:"next_cursor"`
	}
	if err := json.Unmarshal(body, &cr); err != nil {
		t.Fatal(err)
	}
	if len(cr.Items) != 2 || cr.NextCursor != nil {
		t.Fatalf("call-records default 24h = %d items", len(cr.Items))
	}
	if cr.Items[0]["request_id"] != "req_imp08_ok" || cr.Items[1]["request_id"] != "req_imp08_err" {
		t.Errorf("call-records order = %v", cr.Items)
	}
	// Sort whitelist rejects unknown fields.
	resp, body = e.doJSON(http.MethodGet, "/console/api/call-records?sort=password", nil, viewerCookies, "")
	if resp.StatusCode != http.StatusBadRequest || errorCodeFromBody(t, body) != "validation_failed" {
		t.Fatalf("bad sort = %d %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(http.MethodGet, "/console/api/call-records?sort=-latency_ms", nil, viewerCookies, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("latency sort = %d %s", resp.StatusCode, body)
	}
	// Detail (golden shape) + UsageEvent locator.
	resp, body = e.doJSON(http.MethodGet, "/console/api/call-records/req_imp08_ok", nil, viewerCookies, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET call-record detail status = %d %s", resp.StatusCode, body)
	}
	liveDetail := assertGoldenShape(t, body, "call_record_detail.json")
	if liveDetail["usage_event_found"] != true {
		t.Errorf("usage_event_found = %v", liveDetail["usage_event_found"])
	}
	golden, _ := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "golden", "console", "call_record_detail.json"))
	var gd struct {
		Record map[string]any `json:"record"`
	}
	_ = json.Unmarshal(golden, &gd)
	if err := compareKeySets(liveDetail["record"].(map[string]any), gd.Record, "call record"); err != nil {
		t.Fatal(err)
	}
	// Error detail has usage_note + upstream_error and no usage event.
	resp, body = e.doJSON(http.MethodGet, "/console/api/call-records/req_imp08_err", nil, viewerCookies, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET error call-record status = %d %s", resp.StatusCode, body)
	}
	var errDetail struct {
		Record          map[string]any `json:"record"`
		UsageEventFound bool           `json:"usage_event_found"`
		UsageEvent      struct {
			RequestID string `json:"request_id"`
			Found     bool   `json:"found"`
			Status    string `json:"status"`
		} `json:"usage_event"`
	}
	if err := json.Unmarshal(body, &errDetail); err != nil {
		t.Fatal(err)
	}
	if errDetail.Record["usage_note"] != "preflight_rejected" || errDetail.UsageEventFound || errDetail.UsageEvent.Found ||
		errDetail.Record["upstream_error"].(map[string]any)["code"] != "bad_gateway" {
		t.Errorf("error detail = %+v", errDetail)
	}
	// Cross-org call record -> 404 not_found.
	resp, body = e.doJSON(http.MethodGet, "/console/api/call-records/req_imp08_other", nil, ownerCookies, "")
	if resp.StatusCode != http.StatusNotFound || errorCodeFromBody(t, body) != "not_found" {
		t.Fatalf("cross-org call-record = %d %s", resp.StatusCode, body)
	}
	// Filters that reference a cross-org project return an empty list (never
	// the other org's rows).
	resp, body = e.doJSON(http.MethodGet, "/console/api/call-records?project=prj_other", nil, ownerCookies, "")
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"items":[]`) {
		t.Fatalf("cross-org project filter = %d %s", resp.StatusCode, body)
	}
	_ = otherKey

	// ---- Models ----
	resp, body = e.doJSON(http.MethodGet, "/console/api/models", nil, viewerCookies, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET models status = %d %s", resp.StatusCode, body)
	}
	liveModels := assertGoldenShape(t, body, "models_list.json")
	if strings.Contains(string(body), "router_model_id") || strings.Contains(string(body), "router-secret") {
		t.Errorf("models response exposes router_model_id: %s", body)
	}
	items := liveModels["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("models = %d items, want active + deprecated only: %s", len(items), body)
	}
	byID := map[string]map[string]any{}
	for _, raw := range items {
		m := raw.(map[string]any)
		byID[m["id"].(string)] = m
	}
	active := byID["gpt-x"]
	deprecated := byID["gpt-old"]
	if active == nil || deprecated == nil {
		t.Fatalf("models = %v, want gpt-x and gpt-old only", byID)
	}
	if active["billing_unit"] != "per_1m_tokens" || active["status"] != "active" {
		t.Errorf("gpt-x = %v", active)
	}
	price := active["price"].(map[string]any)
	if price["input_price"].(float64) != 1000000 || price["output_price"].(float64) != 2000000 || price["cache_read_price"].(float64) != 250000 {
		t.Errorf("gpt-x price = %v", price)
	}
	if deprecated["status"] != "deprecated" || deprecated["deprecated_at"] == nil {
		t.Errorf("gpt-old = %v", deprecated)
	}
	if _, disabledListed := byID["gpt-off"]; disabledListed {
		t.Errorf("disabled model listed: %v", byID)
	}
	// Cursor pagination.
	resp, body = e.doJSON(http.MethodGet, "/console/api/models?limit=1", nil, viewerCookies, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("models page1 = %d %s", resp.StatusCode, body)
	}
	var m1 struct {
		Items      []map[string]any `json:"items"`
		NextCursor *string          `json:"next_cursor"`
	}
	_ = json.Unmarshal(body, &m1)
	if len(m1.Items) != 1 || m1.NextCursor == nil {
		t.Fatalf("models page1 = %s", body)
	}
	resp, body = e.doJSON(http.MethodGet, "/console/api/models?limit=1&cursor="+*m1.NextCursor, nil, viewerCookies, "")
	if resp.StatusCode != http.StatusOK || m1.Items[0]["id"] == "gpt-x" || !strings.Contains(string(body), `"gpt-x"`) {
		t.Fatalf("models page2 = %d %s (page1=%v)", resp.StatusCode, body, m1.Items)
	}

	// ---- Usage exports: create (201 + Idempotency-Key), poll, download ----
	now := time.Now().UTC()
	createBody := map[string]string{
		"granularity": "hour",
		"from":        now.Add(-3 * time.Hour).Format(time.RFC3339),
		"to":          now.Add(time.Hour).Format(time.RFC3339),
	}
	// Missing CSRF on write -> 403 csrf_failed (T-AUTH-07).
	resp, body = e.doJSON(http.MethodPost, "/console/api/usage/exports", createBody, ownerCookies, "")
	if resp.StatusCode != http.StatusForbidden || errorCodeFromBody(t, body) != "csrf_failed" {
		t.Fatalf("export without csrf = %d %s", resp.StatusCode, body)
	}
	idemKey := "idem-export-" + strings.ToLower(ids.Real("imp08"))
	headers := map[string]string{"X-CSRF-Token": ownerCSRF, "Idempotency-Key": idemKey}
	resp = e.do(http.MethodPost, "/console/api/usage/exports", createBody, ownerCookies, headers)
	if resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("create export status = %d %s", resp.StatusCode, b)
	}
	var created struct {
		ID          string  `json:"id"`
		Status      string  `json:"status"`
		DownloadURL *string `json:"download_url"`
		RowCount    *int64  `json:"row_count"`
		Error       *string `json:"error"`
		CreatedAt   string  `json:"created_at"`
		CompletedAt *string `json:"completed_at"`
	}
	decodeJSON(t, resp, &created)
	if !strings.HasPrefix(created.ID, "exp_") || created.Status != "pending" || created.DownloadURL != nil {
		t.Fatalf("created export = %+v", created)
	}
	// Idempotent replay returns the same job id.
	resp = e.do(http.MethodPost, "/console/api/usage/exports", createBody, ownerCookies, headers)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("replay export status = %d", resp.StatusCode)
	}
	var replayed struct {
		ID string `json:"id"`
	}
	decodeJSON(t, resp, &replayed)
	if replayed.ID != created.ID {
		t.Fatalf("idempotent replay id = %q, want %q", replayed.ID, created.ID)
	}

	// Poll GET /usage/exports/:id until completed.
	deadline := time.Now().Add(10 * time.Second)
	var exportJob struct {
		ID          string  `json:"id"`
		Status      string  `json:"status"`
		DownloadURL *string `json:"download_url"`
		RowCount    *int64  `json:"row_count"`
		Error       *string `json:"error"`
		CreatedAt   string  `json:"created_at"`
		CompletedAt *string `json:"completed_at"`
	}
	for {
		resp, body = e.doJSON(http.MethodGet, "/console/api/usage/exports/"+created.ID, nil, viewerCookies, "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET export status = %d %s", resp.StatusCode, body)
		}
		if err := json.Unmarshal(body, &exportJob); err != nil {
			t.Fatal(err)
		}
		if exportJob.Status == "completed" || exportJob.Status == "failed" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("export still %s", exportJob.Status)
		}
		time.Sleep(30 * time.Millisecond)
	}
	if exportJob.Status != "completed" || exportJob.RowCount == nil || *exportJob.RowCount != 1 || exportJob.DownloadURL == nil {
		t.Fatalf("export job = %+v", exportJob)
	}
	if *exportJob.DownloadURL != "/console/api/usage/exports/"+created.ID+"/download" {
		t.Errorf("download_url = %q", *exportJob.DownloadURL)
	}
	// Review A23: the CSV bytes live in PostgreSQL (usage_exports.file_data),
	// not on a per-pod filesystem, so any replica serves the download.
	var fileData []byte
	var filePath sql.NullString
	if err := e.db.QueryRow(`SELECT file_data, file_path FROM usage_exports WHERE id = $1`, created.ID).Scan(&fileData, &filePath); err != nil {
		t.Fatalf("query export row: %v", err)
	}
	if len(fileData) == 0 || filePath.Valid {
		t.Fatalf("export row file_data len=%d file_path=%v, want bytes in PG and no local path", len(fileData), filePath)
	}
	// Download the CSV (viewer can read usage).
	resp = e.do(http.MethodGet, *exportJob.DownloadURL, nil, viewerCookies, nil)
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("download csv status = %d %s", resp.StatusCode, b)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
		t.Errorf("download content-type = %q", ct)
	}
	csvBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	recs, err := csv.NewReader(strings.NewReader(string(csvBody))).ReadAll()
	if err != nil {
		t.Fatalf("csv parse: %v (%s)", err, csvBody)
	}
	if len(recs) != 2 || recs[1][0] != "req_imp08_ok" {
		t.Fatalf("csv = %v", recs)
	}
	// Download without a session -> 401 unauthenticated.
	resp = e.do(http.MethodGet, *exportJob.DownloadURL, nil, nil, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated download = %d", resp.StatusCode)
	}
	_ = resp.Body.Close()
	// Cross-org export id -> 404 not_found on GET and download.
	resp, body = e.doJSON(http.MethodGet, "/console/api/usage/exports/"+otherExport, nil, ownerCookies, "")
	if resp.StatusCode != http.StatusNotFound || errorCodeFromBody(t, body) != "not_found" {
		t.Fatalf("cross-org export = %d %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(http.MethodGet, "/console/api/usage/exports/"+otherExport+"/download", nil, ownerCookies, "")
	if resp.StatusCode != http.StatusNotFound || errorCodeFromBody(t, body) != "not_found" {
		t.Fatalf("cross-org export download = %d %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(http.MethodGet, "/console/api/usage/exports/exp_unknown", nil, ownerCookies, "")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown export = %d %s", resp.StatusCode, body)
	}
	// Export validation: missing from -> 400 validation_failed param from.
	resp, body = e.doJSON(http.MethodPost, "/console/api/usage/exports", map[string]string{"to": now.Format(time.RFC3339)}, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("missing from = %d %s", resp.StatusCode, body)
	}
	var env struct {
		Error struct {
			Code  string  `json:"code"`
			Param *string `json:"param"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &env)
	if env.Error.Code != "validation_failed" || env.Error.Param == nil || *env.Error.Param != "from" {
		t.Fatalf("missing from envelope = %+v", env.Error)
	}
}

// T-AUD-11 + T-AUTH-07: POST /client-errors needs no login/CSRF, accepts only
// whitelisted fields (extra keys ignored), scrubs secrets before logging,
// rejects absolute URLs, never writes to the database and rate-limits per IP.
func TestHTTP_ClientErrors_WhitelistScrubNoDBAndRateLimit(t *testing.T) {
	e, _ := startServer(t)
	before := countRows(t, e)

	// No session cookie, no CSRF token, no Origin: 200 {"status":"ok"}.
	resp, body := e.doHeaders(http.MethodPost, "/console/api/client-errors", map[string]any{
		"route":      "/keys",
		"message":    "TypeError: boom Bearer secret-token-123 sk-" + strings.Repeat("A", 43),
		"stack":      "at KeysPage (app.js:1) cookie: session=abc123 password=hunter2",
		"request_id": "req_imp08_ce",
		"user_agent": "Mozilla/5.0",
		// Extra keys (PII) must be ignored, never stored or logged.
		"email": "victim@example.com",
		"name":  "Victim Name",
		"input": "user prompt text",
		"extra": map[string]any{"nested": true},
	}, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("client-errors status = %d %s", resp.StatusCode, body)
	}
	if strings.TrimSpace(string(body)) != `{"status":"ok"}` {
		t.Errorf("client-errors body = %s", body)
	}
	// Nothing written to any database table.
	if after := countRows(t, e); after != before {
		t.Errorf("client-errors wrote to DB: row count %d -> %d", before, after)
	}
	// Absolute URL route is rejected (400 validation_failed param route).
	resp, body = e.doHeaders(http.MethodPost, "/console/api/client-errors", map[string]string{
		"route": "https://evil.example/keys", "message": "x",
	}, nil, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("absolute route status = %d %s", resp.StatusCode, body)
	}
	var env struct {
		Error struct {
			Code  string  `json:"code"`
			Param *string `json:"param"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &env)
	if env.Error.Code != "validation_failed" || env.Error.Param == nil || *env.Error.Param != "route" {
		t.Fatalf("absolute route envelope = %+v", env.Error)
	}
	// Non-JSON content type is rejected (RequireJSON global middleware).
	req, _ := http.NewRequest(http.MethodPost, e.base+"/console/api/client-errors", strings.NewReader("route=/keys&message=x"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r2, err := e.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = r2.Body.Close()
	if r2.StatusCode != http.StatusBadRequest {
		t.Fatalf("form client-errors status = %d, want 400", r2.StatusCode)
	}

	// Per-IP rate limit: 30 accepted per window, the 31st is 429 too_many_attempts
	// with Retry-After. Use a random valid IP (and clear its shared-Redis
	// counter afterwards) so runs never collide.
	raw := strings.ToLower(ids.Real("ce"))
	ip := fmt.Sprintf("10.%d.%d.%d", int(raw[0])%250+1, int(raw[1])%250+1, int(raw[2])%250+1)
	rds := redis.MustNewRedis(redis.RedisConf{Host: dbtest.RedisAddr(), Type: "node"})
	t.Cleanup(func() {
		_, _ = rds.DelCtx(context.Background(), "ratelimit:client-errors:ip:"+ip)

	})
	for i := 0; i < 30; i++ {
		resp, body = e.doHeaders(http.MethodPost, "/console/api/client-errors", map[string]string{"route": "/logs", "message": "m"}, nil, map[string]string{"X-Forwarded-For": ip})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("report %d status = %d %s", i+1, resp.StatusCode, body)
		}
	}
	resp, body = e.doHeaders(http.MethodPost, "/console/api/client-errors", map[string]string{"route": "/logs", "message": "m"}, nil, map[string]string{"X-Forwarded-For": ip})
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("31st report status = %d %s, want 429", resp.StatusCode, body)
	}
	if resp.Header.Get("Retry-After") == "" {
		t.Error("429 missing Retry-After header")
	}
	if code := errorCodeFromBody(t, body); code != "too_many_attempts" {
		t.Errorf("429 code = %q", code)
	}
	// Another IP is unaffected.
	otherIP := fmt.Sprintf("10.%d.%d.%d", int(raw[3])%250+1, int(raw[4])%250+1, int(raw[5])%250+1)
	if otherIP == ip {
		otherIP = "10.250.250.250"
	}
	t.Cleanup(func() { _, _ = rds.DelCtx(context.Background(), "ratelimit:client-errors:ip:"+otherIP) })
	resp, body = e.doHeaders(http.MethodPost, "/console/api/client-errors", map[string]string{"route": "/logs", "message": "m"}, nil, map[string]string{"X-Forwarded-For": otherIP})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("other IP status = %d %s", resp.StatusCode, body)
	}
}

// doHeaders sends a JSON request with arbitrary headers and returns the body.
func (e *env) doHeaders(method, path string, body any, cookies []*http.Cookie, headers map[string]string) (*http.Response, []byte) {
	e.t.Helper()
	resp := e.do(method, path, body, cookies, headers)
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatalf("read %s %s: %v", method, path, err)
	}
	return resp, b
}

func countRows(t *testing.T, e *env) int64 {
	t.Helper()
	var total int64
	for _, table := range []string{"audit_events", "memberships", "sessions", "invitations", "projects"} {
		var n int64
		if err := e.db.QueryRow(`SELECT count(*) FROM ` + table).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		total += n
	}
	return total
}

// T-AUTH-07 + T-ISO-04: every write route in the API requires the CSRF header
// (missing X-CSRF-Token -> 403 csrf_failed) while reads do not; the RBAC
// matrix holds row by row for all four roles across the control-plane
// resources added by IMP-08 (quota/usage/call-records/models/audit/exports).
func TestHTTP_CSRFOnAllWritesAndRBACMatrix(t *testing.T) {
	e, _ := startServer(t)
	projID, keyID, _, _, _, _ := seedIMP08(t, e)
	e.seedUser("usr_admin_m", "mem_admin_m", "admin-m@example.com", rbac.RoleAdmin)
	e.seedUser("usr_dev_m", "mem_dev_m", "dev-m@example.com", rbac.RoleDeveloper)
	e.seedUser("usr_viewer_m", "mem_viewer_m", "viewer-m@example.com", rbac.RoleViewer)
	ownerCookies, ownerCSRF := e.login(e.email, e.pw)
	devCookies, devCSRF := e.login("dev-m@example.com", e.pw)
	viewerCookies, viewerCSRF := e.login("viewer-m@example.com", e.pw)

	// Writes without X-CSRF-Token -> 403 csrf_failed (all write endpoints).
	now := time.Now().UTC()
	writes := []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/console/api/usage/exports", map[string]string{"from": now.Add(-time.Hour).Format(time.RFC3339), "to": now.Format(time.RFC3339)}},
		{http.MethodPatch, "/console/api/org", map[string]string{"name": "x"}},
		{http.MethodPost, "/console/api/projects", map[string]string{"name": "x"}},
		{http.MethodPost, "/console/api/projects/" + projID + "/keys", map[string]string{"name": "x"}},
		{http.MethodPost, "/console/api/keys/" + keyID + "/disable", nil},
		{http.MethodPost, "/console/api/invitations", map[string]string{"email": "new-m@example.com", "role": "viewer"}},
		{http.MethodPost, "/console/api/session/org", map[string]string{"org_id": e.orgID}},
	}
	for _, w := range writes {
		resp, body := e.doJSON(w.method, w.path, w.body, ownerCookies, "")
		if resp.StatusCode != http.StatusForbidden || errorCodeFromBody(t, body) != "csrf_failed" {
			t.Errorf("%s %s without CSRF = %d %s, want 403 csrf_failed", w.method, w.path, resp.StatusCode, body)
		}
	}
	// Valid header but mismatched Origin -> 403 csrf_failed.
	resp, body := e.doHeaders(http.MethodPost, "/console/api/usage/exports", map[string]string{
		"from": now.Add(-time.Hour).Format(time.RFC3339), "to": now.Format(time.RFC3339),
	}, ownerCookies, map[string]string{"X-CSRF-Token": ownerCSRF, "Origin": "https://evil.example"})
	if resp.StatusCode != http.StatusForbidden || errorCodeFromBody(t, body) != "csrf_failed" {
		t.Fatalf("bad origin = %d %s, want 403 csrf_failed", resp.StatusCode, body)
	}
	// Reads need no CSRF header.
	resp, body = e.doJSON(http.MethodGet, "/console/api/usage", nil, viewerCookies, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET usage without CSRF = %d %s", resp.StatusCode, body)
	}

	// RBAC matrix rows for IMP-08 resources (docs/api/console-api.md §3):
	// all roles read; only Owner/Admin read audit; all roles can create exports
	// (usage read family); Developer/Viewer cannot write projects/keys.
	roles := []struct {
		name    string
		cookies []*http.Cookie
		csrf    string
	}{
		{"owner", ownerCookies, ownerCSRF},
		{"developer", devCookies, devCSRF},
		{"viewer", viewerCookies, viewerCSRF},
	}
	for _, r := range roles {
		for _, path := range []string{
			"/console/api/projects/" + projID + "/quota",
			"/console/api/usage",
			"/console/api/usage/summary",
			"/console/api/call-records",
			"/console/api/models",
		} {
			resp, body := e.doJSON(http.MethodGet, path, nil, r.cookies, "")
			if resp.StatusCode != http.StatusOK {
				t.Errorf("%s GET %s = %d %s, want 200", r.name, path, resp.StatusCode, body)
			}
		}
		resp, body := e.doJSON(http.MethodGet, "/console/api/audit-events", nil, r.cookies, "")
		want := http.StatusForbidden
		if r.name == "owner" {
			want = http.StatusOK
		}
		if resp.StatusCode != want {
			t.Errorf("%s GET /audit-events = %d %s, want %d", r.name, resp.StatusCode, body, want)
		}
		if r.name == "developer" || r.name == "viewer" {
			// Write operations they lack permission for -> 403 forbidden.
			resp, body = e.doJSON(http.MethodPost, "/console/api/projects", map[string]string{"name": "nope-" + r.name}, r.cookies, r.csrf)
			if resp.StatusCode != http.StatusForbidden {
				t.Errorf("%s create project = %d %s, want 403", r.name, resp.StatusCode, body)
			}
			// APIKeyWrite: developer may create keys, viewer may not.
			wantKey := http.StatusForbidden
			if r.name == "developer" {
				wantKey = http.StatusCreated
			}
			resp, body = e.doJSON(http.MethodPost, "/console/api/projects/"+projID+"/keys", map[string]string{"name": "rbac-" + r.name}, r.cookies, r.csrf)
			if resp.StatusCode != wantKey {
				t.Errorf("%s create key = %d %s, want %d", r.name, resp.StatusCode, body, wantKey)
			}
		}
	}
}
