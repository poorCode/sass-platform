package server_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/partition"
	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
)

// personalQuotaResp mirrors GET /personal/quota.
type personalQuotaResp struct {
	MonthlyPTMicro        int64  `json:"monthly_pt_micro"`
	UsedPTMicro           int64  `json:"used_pt_micro"`
	RemainingPTMicro      int64  `json:"remaining_pt_micro"`
	Source                string `json:"source"`
	DefaultMonthlyPTMicro int64  `json:"default_monthly_pt_micro"`
	PeriodStart           string `json:"period_start"`
	PeriodEnd             string `json:"period_end"`
	ResetAt               string `json:"reset_at"`
	Exhausted             bool   `json:"exhausted"`
	Month                 struct {
		Requests      int64 `json:"requests"`
		TotalTokens   int64 `json:"total_tokens"`
		PTMicro       int64 `json:"pt_micro"`
		CoveredModels int64 `json:"covered_models"`
	} `json:"month"`
}

type memberItemResp struct {
	ID            string  `json:"id"`
	UserID        string  `json:"user_id"`
	Email         string  `json:"email"`
	Role          string  `json:"role"`
	Status        string  `json:"status"`
	LastLoginAt   *string `json:"last_login_at"`
	PersonalQuota *struct {
		MonthlyPTMicro int64  `json:"monthly_pt_micro"`
		UsedPTMicro    int64  `json:"used_pt_micro"`
		Source         string `json:"source"`
	} `json:"personal_quota"`
}

// Ensure the usage_costs / usage_events partitions exist for the given month
// (the fake-clock month if a test pins one, otherwise the real current UTC
// month).
func ensureLedgerMonth(t *testing.T, e *env, month time.Time) {
	t.Helper()
	for _, table := range []string{"usage_costs", "usage_events", "usage_aggregates"} {
		if _, err := partition.EnsureMonth(context.Background(), e.db, table, month); err != nil {
			t.Fatalf("ensure %s partition: %v", table, err)
		}
	}
}

func monthStartUTC(t *testing.T, now time.Time) time.Time {
	t.Helper()
	now = now.UTC()
	return time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// seedUsageCost inserts one usage_costs ledger row for (org, user) at at.
func (e *env) seedUsageCost(requestID string, userID string, at time.Time, ptMicro int64, modelID, modelName string) {
	e.t.Helper()
	if _, err := e.db.Exec(`INSERT INTO usage_costs
		(request_id, event_time, org_id, project_id, api_key_id, user_id, model_id, model_name,
		 list_cost_micro, multiplier_micro, pt_micro, price_version_id)
		VALUES ($1, $2, $3, 'prj_pq', 'pky_pq', $4, $5, $6, $7, 1000000, $7, NULL)`,
		requestID, at.UTC(), e.orgID, userID, modelID, modelName, ptMicro); err != nil {
		e.t.Fatalf("seed usage_costs %s: %v", requestID, err)
	}
}

// seedUserAggregate inserts one day aggregate row for (org, user) at dayStart.
func (e *env) seedUserAggregate(userID string, dayStart time.Time, modelID string, requests, totalTokens int64) {
	e.t.Helper()
	if _, err := e.db.Exec(`INSERT INTO usage_aggregates
		(granularity, bucket_start, org_id, project_id, api_key_id, model_id, user_id,
		 requests, input_tokens, output_tokens, cache_read_tokens, total_tokens)
		VALUES ('day', $1, $2, 'prj_pq', 'pky_pq', $3, $4, $5, $6, 0, 0, $6)`,
		dayStart.UTC(), e.orgID, modelID, userID, requests, totalTokens); err != nil {
		e.t.Fatalf("seed usage_aggregates: %v", err)
	}
}

// T-PQ-06 (quota part): GET /personal/quota returns the session user's
// effective personal quota for the current UTC Quota Period — default when no
// row exists, "set" when an admin set one, 0 = exhausted/forbidden, negative
// remaining when overspent, month KPI from usage_aggregates + usage_costs,
// and only the caller's own data (other members'/orgs' rows never leak).
func TestHTTP_PersonalQuota_DefaultSetZeroExhaustedAndKPI(t *testing.T) {
	e, _ := startServer(t)
	now := time.Now().UTC()
	monthStart := monthStartUTC(t, now)
	nextMonth := monthStart.AddDate(0, 1, 0)
	ensureLedgerMonth(t, e, monthStart)
	prevMonth := monthStart.AddDate(0, -1, 0)
	ensureLedgerMonth(t, e, prevMonth)

	e.seedUser("usr_dev_pq5", "mem_dev_pq5", "dev-pq5@example.com", rbac.RoleDeveloper)
	e.seedUser("usr_viewer_pq5", "mem_viewer_pq5", "viewer-pq5@example.com", rbac.RoleViewer)
	ownerCookies, ownerCSRF := e.login(e.email, e.pw)
	devCookies, devCSRF := e.login("dev-pq5@example.com", e.pw)
	viewerCookies, viewerCSRF := e.login("viewer-pq5@example.com", e.pw)

	// --- 1. Default source: no personal_quotas row → 200 pt platform default.
	resp, body := e.doJSON(http.MethodGet, "/console/api/personal/quota", nil, viewerCookies, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET default quota = %d %s", resp.StatusCode, body)
	}
	var got personalQuotaResp
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got.MonthlyPTMicro != 200_000_000 || got.UsedPTMicro != 0 || got.RemainingPTMicro != 200_000_000 ||
		got.Source != "default" || got.DefaultMonthlyPTMicro != 200_000_000 || got.Exhausted {
		t.Fatalf("default quota = %+v, want 200pt default / 0 used / not exhausted", got)
	}
	if got.PeriodStart != monthStart.Format(time.RFC3339) || got.PeriodEnd != nextMonth.Format(time.RFC3339) ||
		got.ResetAt != nextMonth.Format(time.RFC3339) {
		t.Fatalf("period = %q → %q reset %q, want %q → %q", got.PeriodStart, got.PeriodEnd, got.ResetAt,
			monthStart.Format(time.RFC3339), nextMonth.Format(time.RFC3339))
	}
	if got.Month.Requests != 0 || got.Month.TotalTokens != 0 || got.Month.PTMicro != 0 || got.Month.CoveredModels != 0 {
		t.Fatalf("empty month KPI = %+v, want zeros", got.Month)
	}

	// --- 2. Set source + month KPI: usage_costs current-month rows for the
	// developer (2 models, 30 + 12.5 pt = 42.5 pt) and an aggregate; another
	// member's, another org's and last month's rows must not count.
	e.seedUsageCost("req_pq5_a", "usr_dev_pq5", monthStart.Add(2*time.Hour), 30_000_000, "mdl_gpt", "gpt-x")
	e.seedUsageCost("req_pq5_b", "usr_dev_pq5", monthStart.Add(3*time.Hour), 12_500_000, "mdl_claude", "claude-x")
	e.seedUsageCost("req_pq5_prev", "usr_dev_pq5", monthStart.Add(-time.Hour), 99_000_000, "mdl_gpt", "gpt-x")
	e.seedUsageCost("req_pq5_other_user", "usr_viewer_pq5", monthStart.Add(time.Hour), 77_000_000, "mdl_gpt", "gpt-x")
	if _, err := e.db.Exec(`INSERT INTO usage_costs
		(request_id, event_time, org_id, project_id, api_key_id, user_id, model_id, model_name,
		 list_cost_micro, multiplier_micro, pt_micro)
		VALUES ('req_pq5_other_org', $1, 'org_someone_else', 'prj_x', 'pky_x', 'usr_dev_pq5', 'mdl_gpt', 'gpt-x', 5, 1000000, 5000000)`,
		monthStart.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	e.seedUserAggregate("usr_dev_pq5", monthStart, "mdl_gpt", 3, 1500)
	e.seedUserAggregate("usr_dev_pq5", monthStart, "mdl_claude", 2, 800)
	e.seedUserAggregate("usr_dev_pq5", monthStart.AddDate(0, -1, 0), "mdl_gpt", 9, 9000) // last month
	e.seedUserAggregate("usr_viewer_pq5", monthStart, "mdl_gpt", 4, 400)
	// Usage row with user_id = '' (project key calls) must not count for anyone.
	e.seedUserAggregate("", monthStart, "mdl_gpt", 5, 500)

	// Admin sets the developer's quota to 50 pt via PATCH.
	resp, body = e.doJSON(http.MethodPatch, "/console/api/members/mem_dev_pq5/personal-quota",
		map[string]int64{"monthly_pt_micro": 50_000_000}, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH personal quota = %d %s, want 200", resp.StatusCode, body)
	}
	var member memberItemResp
	if err := json.Unmarshal(body, &member); err != nil {
		t.Fatal(err)
	}
	if member.ID != "mem_dev_pq5" || member.UserID != "usr_dev_pq5" || member.Email != "dev-pq5@example.com" ||
		member.Role != rbac.RoleDeveloper || member.Status != "active" ||
		member.PersonalQuota == nil || member.PersonalQuota.MonthlyPTMicro != 50_000_000 ||
		member.PersonalQuota.UsedPTMicro != 42_500_000 || member.PersonalQuota.Source != "set" {
		t.Fatalf("PATCH response member = %+v (quota %+v)", member, member.PersonalQuota)
	}
	if member.LastLoginAt == nil {
		t.Fatal("PATCH response (Owner caller) missing last_login_at")
	}

	// Developer now sees the set quota, 42.5 pt used, 7.5 pt remaining, and
	// the current-month KPI (5 requests / 2300 tokens / 42.5 pt / 2 models).
	resp, body = e.doJSON(http.MethodGet, "/console/api/personal/quota", nil, devCookies, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET set quota = %d %s", resp.StatusCode, body)
	}
	got = personalQuotaResp{}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got.MonthlyPTMicro != 50_000_000 || got.UsedPTMicro != 42_500_000 || got.RemainingPTMicro != 7_500_000 ||
		got.Source != "set" || got.DefaultMonthlyPTMicro != 200_000_000 || got.Exhausted {
		t.Fatalf("set quota = %+v, want 50pt set / 42.5 used / 7.5 remaining / not exhausted", got)
	}
	if got.Month.Requests != 5 || got.Month.TotalTokens != 2300 || got.Month.PTMicro != 42_500_000 || got.Month.CoveredModels != 2 {
		t.Fatalf("month KPI = %+v, want 5 / 2300 / 42500000 / 2", got.Month)
	}
	// Viewer's own quota is untouched (still default, 0 used despite having a
	// ledger row? no — viewer has 77 pt used on their own ledger row).
	resp, body = e.doJSON(http.MethodGet, "/console/api/personal/quota", nil, viewerCookies, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET viewer quota = %d %s", resp.StatusCode, body)
	}
	got = personalQuotaResp{}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got.MonthlyPTMicro != 200_000_000 || got.Source != "default" || got.UsedPTMicro != 77_000_000 ||
		got.Month.Requests != 4 || got.Month.TotalTokens != 400 || got.Month.CoveredModels != 1 {
		t.Fatalf("viewer quota = %+v, want own 77pt used / 200pt default / own KPI", got)
	}

	// --- 3. Exhausted/overspent: set 40 pt (< 42.5 used) → remaining negative,
	// exhausted true; month KPI unchanged.
	resp, body = e.doJSON(http.MethodPatch, "/console/api/members/mem_dev_pq5/personal-quota",
		map[string]int64{"monthly_pt_micro": 40_000_000}, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH lower quota = %d %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(http.MethodGet, "/console/api/personal/quota", nil, devCookies, "")
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got.UsedPTMicro != 42_500_000 || got.RemainingPTMicro != -2_500_000 || !got.Exhausted || got.Source != "set" {
		t.Fatalf("overspent quota = %+v, want remaining -2.5pt / exhausted", got)
	}

	// --- 4. Explicit 0 quota (禁止调用): effective 0, source set, exhausted.
	resp, body = e.doJSON(http.MethodPatch, "/console/api/members/mem_viewer_pq5/personal-quota",
		map[string]int64{"monthly_pt_micro": 0}, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH zero quota = %d %s", resp.StatusCode, body)
	}
	if err := json.Unmarshal(body, &member); err != nil || member.PersonalQuota == nil ||
		member.PersonalQuota.MonthlyPTMicro != 0 || member.PersonalQuota.Source != "set" {
		t.Fatalf("PATCH zero member = %+v (%v)", member, err)
	}
	resp, body = e.doJSON(http.MethodGet, "/console/api/personal/quota", nil, viewerCookies, "")
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got.MonthlyPTMicro != 0 || got.Source != "set" || got.RemainingPTMicro != -77_000_000 || !got.Exhausted {
		t.Fatalf("zero quota = %+v, want 0 set exhausted remaining -77pt", got)
	}

	// --- 5. RBAC: developer and viewer cannot set quotas (403 forbidden).
	for _, tc := range []struct {
		name    string
		cookies []*http.Cookie
		csrf    string
	}{
		{"developer", devCookies, devCSRF},
		{"viewer", viewerCookies, viewerCSRF},
	} {
		resp, body := e.doJSON(http.MethodPatch, "/console/api/members/mem_dev_pq5/personal-quota",
			map[string]int64{"monthly_pt_micro": 1}, tc.cookies, tc.csrf)
		if resp.StatusCode != http.StatusForbidden || errorCodeFromBody(t, body) != "forbidden" {
			t.Errorf("%s PATCH personal-quota = %d %s, want 403 forbidden", tc.name, resp.StatusCode, body)
		}
	}

	// --- 6. CSRF: write without X-CSRF-Token → 403 csrf_failed.
	resp, body = e.doJSON(http.MethodPatch, "/console/api/members/mem_dev_pq5/personal-quota",
		map[string]int64{"monthly_pt_micro": 1}, ownerCookies, "")
	if resp.StatusCode != http.StatusForbidden || errorCodeFromBody(t, body) != "csrf_failed" {
		t.Fatalf("PATCH without CSRF = %d %s, want 403 csrf_failed", resp.StatusCode, body)
	}

	// --- 7. Unauthenticated GET → 401 unauthenticated.
	resp, body = e.doJSON(http.MethodGet, "/console/api/personal/quota", nil, nil, "")
	if resp.StatusCode != http.StatusUnauthorized || errorCodeFromBody(t, body) != "unauthenticated" {
		t.Fatalf("GET without session = %d %s, want 401 unauthenticated", resp.StatusCode, body)
	}
}

// T-PQ-07 (set part): PATCH /members/:id/personal-quota validation —
// missing, non-numeric, non-integer and negative monthly_pt_micro are 400
// validation_failed param monthly_pt_micro; unknown, removed and cross-org
// member ids are 404 not_found.
func TestHTTP_PatchPersonalQuota_ValidationAndNotFound(t *testing.T) {
	e, _ := startServer(t)
	e.seedUser("usr_dev_pqv", "mem_dev_pqv", "dev-pqv@example.com", rbac.RoleDeveloper)
	ownerCookies, ownerCSRF := e.login(e.email, e.pw)

	// Raw JSON bodies so malformed value types reach the handler untouched.
	rawCases := []struct {
		name string
		body string
	}{
		{"missing field", `{}`},
		{"string value", `{"monthly_pt_micro":"abc"}`},
		{"numeric string", `{"monthly_pt_micro":"200"}`},
		{"float value", `{"monthly_pt_micro":12.5}`},
		{"boolean value", `{"monthly_pt_micro":true}`},
		{"null value", `{"monthly_pt_micro":null}`},
		{"negative", `{"monthly_pt_micro":-1}`},
		{"overflow", `{"monthly_pt_micro":9223372036854775808}`},
	}
	for _, tc := range rawCases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodPatch, e.base+"/console/api/members/mem_dev_pqv/personal-quota", strings.NewReader(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", siteOrigin)
			req.Header.Set("X-CSRF-Token", ownerCSRF)
			for _, c := range ownerCookies {
				req.AddCookie(c)
			}
			resp, err := e.client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("%s: status = %d %s, want 400", tc.name, resp.StatusCode, raw)
			}
			var env struct {
				Error struct {
					Code  string  `json:"code"`
					Param *string `json:"param"`
				} `json:"error"`
			}
			if err := json.Unmarshal(raw, &env); err != nil {
				t.Fatal(err)
			}
			if env.Error.Code != "validation_failed" || env.Error.Param == nil || *env.Error.Param != "monthly_pt_micro" {
				t.Fatalf("%s: envelope = %s, want 400 validation_failed param monthly_pt_micro", tc.name, raw)
			}
		})
	}

	// A rejected write leaves no quota row behind.
	var rows int
	if err := e.db.QueryRow(`SELECT count(*) FROM personal_quotas WHERE org_id = $1`, e.orgID).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("personal_quotas rows after invalid writes = %d (%v), want 0", rows, err)
	}

	// Cross-org member id, unknown id and a removed member are all 404 not_found.
	if _, err := e.db.Exec(`INSERT INTO organizations (id, name) VALUES ('org_other_pqv', 'Other')`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO users (user_id, email, password_hash) VALUES ('usr_other_pqv', 'other-pqv@example.com', 'x')`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ('mem_other_pqv', 'usr_other_pqv', 'org_other_pqv', 'owner', 'active')`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO users (user_id, email, password_hash) VALUES ('usr_removed_pqv', 'removed-pqv@example.com', 'x')`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO memberships (mem_id, user_id, org_id, role, status, deleted_at) VALUES ('mem_removed_pqv', 'usr_removed_pqv', $1, 'developer', 'removed', now())`, e.orgID); err != nil {
		t.Fatal(err)
	}
	for _, memID := range []string{"mem_other_pqv", "mem_does_not_exist", "mem_removed_pqv"} {
		resp, body := e.doJSON(http.MethodPatch, "/console/api/members/"+memID+"/personal-quota",
			map[string]int64{"monthly_pt_micro": 100}, ownerCookies, ownerCSRF)
		if resp.StatusCode != http.StatusNotFound || errorCodeFromBody(t, body) != "not_found" {
			t.Errorf("PATCH %s = %d %s, want 404 not_found", memID, resp.StatusCode, body)
		}
	}
}

// T-PQ-07 (set part): the write upserts personal_quotas(updated_by, updated_at),
// writes the tenant audit personal_quota.update (before/after whitelisted to
// monthly_pt_micro + source only), and after commit deletes the gateway config
// cache key quota:personal:cfg:<org_id>:<user_id> so the change takes effect
// immediately (other members' cache keys stay).
func TestHTTP_PatchPersonalQuota_AuditUpdatedByAndCacheInvalidation(t *testing.T) {
	e, _ := startServer(t)
	now := time.Now().UTC()
	ensureLedgerMonth(t, e, monthStartUTC(t, now))
	rds := dbtest.Redis(t)
	e.seedUser("usr_admin_pqa", "mem_admin_pqa", "admin-pqa@example.com", rbac.RoleAdmin)
	e.seedUser("usr_dev_pqa", "mem_dev_pqa", "dev-pqa@example.com", rbac.RoleDeveloper)
	e.seedUser("usr_dev_pqa2", "mem_dev_pqa2", "dev2-pqa@example.com", rbac.RoleDeveloper)
	adminCookies, adminCSRF := e.login("admin-pqa@example.com", e.pw)

	devKey := ratelimit.PersonalQuotaCacheKey(e.orgID, "usr_dev_pqa")
	otherKey := ratelimit.PersonalQuotaCacheKey(e.orgID, "usr_dev_pqa2")
	ctx := context.Background()
	for _, k := range []string{devKey, otherKey} {
		if err := rds.SetexCtx(ctx, k, "200000000", 60); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = rds.DelCtx(ctx, devKey)
		_, _ = rds.DelCtx(ctx, otherKey)
	})

	// Admin (not the owner) sets 320 pt; the row records updated_by = the admin.
	resp, body := e.doJSON(http.MethodPatch, "/console/api/members/mem_dev_pqa/personal-quota",
		map[string]int64{"monthly_pt_micro": 320_000_000}, adminCookies, adminCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin PATCH personal quota = %d %s", resp.StatusCode, body)
	}
	var updatedBy string
	var monthly int64
	var updatedAt time.Time
	if err := e.db.QueryRow(`SELECT monthly_pt_micro, updated_by, updated_at FROM personal_quotas WHERE org_id = $1 AND user_id = 'usr_dev_pqa'`, e.orgID).
		Scan(&monthly, &updatedBy, &updatedAt); err != nil {
		t.Fatalf("read personal_quotas row: %v", err)
	}
	if monthly != 320_000_000 || updatedBy != "usr_admin_pqa" || updatedAt.IsZero() {
		t.Fatalf("stored row = monthly %d updated_by %q updated_at %v", monthly, updatedBy, updatedAt)
	}

	// Config cache key for the target member was deleted; the other member's
	// key survives.
	if exists, err := rds.ExistsCtx(ctx, devKey); err != nil || exists {
		t.Fatalf("target member's personal quota cache key survived (exists=%v err=%v)", exists, err)
	}
	if exists, err := rds.ExistsCtx(ctx, otherKey); err != nil || !exists {
		t.Fatalf("unrelated member's personal quota cache key deleted (exists=%v err=%v)", exists, err)
	}

	// Second write: before = the set 320 pt (source set), after = 150 pt.
	resp, body = e.doJSON(http.MethodPatch, "/console/api/members/mem_dev_pqa/personal-quota",
		map[string]int64{"monthly_pt_micro": 150_000_000}, adminCookies, adminCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("second PATCH = %d %s", resp.StatusCode, body)
	}
	// First write was from the default (200 pt, source default) → 320 pt set.
	rows, err := e.db.Query(`SELECT actor, target_type, target_id, coalesce(before::text, ''), coalesce(after::text, '')
		FROM audit_events WHERE org_id = $1 AND action = 'personal_quota.update' ORDER BY created_at ASC, event_id ASC`, e.orgID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type auditRow struct{ actor, targetType, targetID, before, after string }
	var audits []auditRow
	for rows.Next() {
		var r auditRow
		if err := rows.Scan(&r.actor, &r.targetType, &r.targetID, &r.before, &r.after); err != nil {
			t.Fatal(err)
		}
		audits = append(audits, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(audits) != 2 {
		t.Fatalf("personal_quota.update audit rows = %d (%+v), want 2", len(audits), audits)
	}
	if audits[0].actor != "usr_admin_pqa" || audits[0].targetType != "member" || audits[0].targetID != "mem_dev_pqa" {
		t.Fatalf("audit[0] header = %+v", audits[0])
	}
	var before0, after0, before1, after1 map[string]any
	if err := json.Unmarshal([]byte(audits[0].before), &before0); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(audits[0].after), &after0); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(audits[1].before), &before1); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(audits[1].after), &after1); err != nil {
		t.Fatal(err)
	}
	// Whitelist: only monthly_pt_micro + source on both sides.
	if len(before0) != 2 || len(after0) != 2 || len(before1) != 2 || len(after1) != 2 {
		t.Fatalf("audit payload keys = %v / %v / %v / %v, want only monthly_pt_micro+source", before0, after0, before1, after1)
	}
	if before0["monthly_pt_micro"] != float64(200_000_000) || before0["source"] != "default" ||
		after0["monthly_pt_micro"] != float64(320_000_000) || after0["source"] != "set" {
		t.Fatalf("audit[0] before/after = %v / %v", before0, after0)
	}
	if before1["monthly_pt_micro"] != float64(320_000_000) || before1["source"] != "set" ||
		after1["monthly_pt_micro"] != float64(150_000_000) || after1["source"] != "set" {
		t.Fatalf("audit[1] before/after = %v / %v", before1, after1)
	}

	// A failed write (404 target) writes no audit and leaves the cache alone.
	if err := rds.SetexCtx(ctx, devKey, "150000000", 60); err != nil {
		t.Fatal(err)
	}
	resp, _ = e.doJSON(http.MethodPatch, "/console/api/members/mem_missing_pqa/personal-quota",
		map[string]int64{"monthly_pt_micro": 1}, adminCookies, adminCSRF)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing target status = %d, want 404", resp.StatusCode)
	}
	if exists, err := rds.ExistsCtx(ctx, devKey); err != nil || !exists {
		t.Fatalf("cache key deleted by failed write (exists=%v err=%v)", exists, err)
	}
}

// T-PQ-07: GET /members returns personal_quota {monthly_pt_micro,
// used_pt_micro, source} for Owner and Admin only; Developer and Viewer
// responses omit the field entirely (not null). used_pt_micro is the current
// UTC month's ledger total for each member; a missing row reports the platform
// default with source "default".
func TestHTTP_ListMembers_PersonalQuotaOwnerAdminOnly(t *testing.T) {
	e, _ := startServer(t)
	now := time.Now().UTC()
	monthStart := monthStartUTC(t, now)
	ensureLedgerMonth(t, e, monthStart)
	ensureLedgerMonth(t, e, monthStart.AddDate(0, -1, 0))
	e.seedUser("usr_admin_pqm", "mem_admin_pqm", "admin-pqm@example.com", rbac.RoleAdmin)
	e.seedUser("usr_dev_pqm", "mem_dev_pqm", "dev-pqm@example.com", rbac.RoleDeveloper)
	e.seedUser("usr_viewer_pqm", "mem_viewer_pqm", "viewer-pqm@example.com", rbac.RoleViewer)

	// Owner: explicit row (set 90 pt) with 12.5 pt used this month; dev: no row
	// (default 200 pt) with 3 pt used; viewer: no row, no usage.
	if _, err := e.db.Exec(`INSERT INTO personal_quotas (org_id, user_id, monthly_pt_micro, updated_by)
		VALUES ($1, $2, 90000000, 'usr_admin_pqm')`, e.orgID, e.userID); err != nil {
		t.Fatal(err)
	}
	e.seedUsageCost("req_pqm_owner", e.userID, monthStart.Add(time.Hour), 12_500_000, "mdl_gpt", "gpt-x")
	e.seedUsageCost("req_pqm_dev", "usr_dev_pqm", monthStart.Add(time.Hour), 3_000_000, "mdl_gpt", "gpt-x")
	// Last month's row does not count.
	e.seedUsageCost("req_pqm_dev_prev", "usr_dev_pqm", monthStart.Add(-time.Hour), 50_000_000, "mdl_gpt", "gpt-x")

	ownerCookies, _ := e.login(e.email, e.pw)
	adminCookies, _ := e.login("admin-pqm@example.com", e.pw)
	devCookies, _ := e.login("dev-pqm@example.com", e.pw)
	viewerCookies, _ := e.login("viewer-pqm@example.com", e.pw)

	type listResp struct {
		Items []map[string]json.RawMessage `json:"items"`
	}
	fetch := func(cookies []*http.Cookie) map[string]map[string]json.RawMessage {
		t.Helper()
		resp, body := e.doJSON(http.MethodGet, "/console/api/members", nil, cookies, "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /members = %d %s", resp.StatusCode, body)
		}
		var lr listResp
		if err := json.Unmarshal(body, &lr); err != nil {
			t.Fatal(err)
		}
		byEmail := map[string]map[string]json.RawMessage{}
		for _, item := range lr.Items {
			var email string
			if err := json.Unmarshal(item["email"], &email); err != nil {
				t.Fatal(err)
			}
			byEmail[email] = item
		}
		return byEmail
	}

	// Owner and admin see personal_quota on every member.
	for _, tc := range []struct {
		name    string
		cookies []*http.Cookie
	}{
		{"owner", ownerCookies},
		{"admin", adminCookies},
	} {
		members := fetch(tc.cookies)
		check := func(email string, wantMonthly, wantUsed int64, wantSource string) {
			t.Helper()
			if _, ok := members[email]["personal_quota"]; !ok {
				t.Fatalf("%s: %s missing personal_quota field", tc.name, email)
			}
			var q memberItemResp
			if err := json.Unmarshal(members[email]["personal_quota"], &q.PersonalQuota); err != nil {
				t.Fatal(err)
			}
			if q.PersonalQuota == nil || q.PersonalQuota.MonthlyPTMicro != wantMonthly ||
				q.PersonalQuota.UsedPTMicro != wantUsed || q.PersonalQuota.Source != wantSource {
				t.Fatalf("%s: %s personal_quota = %+v, want %d / %d / %s", tc.name, email,
					q.PersonalQuota, wantMonthly, wantUsed, wantSource)
			}
		}
		check(e.email, 90_000_000, 12_500_000, "set")
		check("dev-pqm@example.com", 200_000_000, 3_000_000, "default")
		check("viewer-pqm@example.com", 200_000_000, 0, "default")
	}

	// Developer and viewer: the field is omitted entirely (not null).
	for _, tc := range []struct {
		name    string
		cookies []*http.Cookie
	}{
		{"developer", devCookies},
		{"viewer", viewerCookies},
	} {
		members := fetch(tc.cookies)
		for email, item := range members {
			if raw, ok := item["personal_quota"]; ok {
				t.Errorf("%s: %s response includes personal_quota = %s, want omitted", tc.name, email, raw)
			}
		}
	}
}
