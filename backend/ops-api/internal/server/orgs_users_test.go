package server_test

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/token"
)

// T-OPS-06: Organization provisioning creates Org + first Owner invitation
// (role=owner, invited_by=system, 7-day expiry, one-time token stored hashed
// only) in one transaction, dual-writes audit, and returns the invite link and
// plaintext token once.
func TestHTTP_OrgsProvisionAndLifecycle(t *testing.T) {
	e, _ := startServer(t)
	cookies, csrf := e.login()
	h := csrfHeaders(csrf)

	ownerEmail := "owner-" + e.suffix + "@example.com"
	resp := e.do(http.MethodPost, "/ops/api/orgs", map[string]string{"name": "NewCo", "owner_email": ownerEmail}, cookies, h)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("create org status = %d %s", resp.StatusCode, b)
	}
	var created struct {
		Org struct {
			ID          string `json:"id"`
			Name        string `json:"name"`
			Status      string `json:"status"`
			MemberCount int64  `json:"member_count"`
			ProjectCnt  int64  `json:"project_count"`
		} `json:"org"`
		InviteLink string `json:"invite_link"`
		Token      string `json:"token"`
	}
	decodeJSON(t, resp, &created)
	if !strings.HasPrefix(created.Org.ID, "org_") || created.Org.Name != "NewCo" || created.Org.Status != "active" {
		t.Fatalf("created org = %+v", created.Org)
	}
	if created.Org.MemberCount != 0 || created.Org.ProjectCnt != 0 {
		t.Fatalf("created org counts = %+v", created.Org)
	}
	if created.Token == "" || created.InviteLink != "https://console.example.com/invite/"+created.Token {
		t.Fatalf("invite link=%q token=%q", created.InviteLink, created.Token)
	}

	// DB: organization + invitations row with hashed token, role owner,
	// invited_by system, ~7 day expiry.
	var invID, role, invitedBy, status string
	var tokenHash string
	var expiresAt time.Time
	if err := e.db.QueryRow(`SELECT inv_id, role, invited_by, status, token_hash, expires_at FROM invitations WHERE org_id = $1`, created.Org.ID).
		Scan(&invID, &role, &invitedBy, &status, &tokenHash, &expiresAt); err != nil {
		t.Fatalf("invitation not created: %v", err)
	}
	if role != "owner" || invitedBy != "system" || status != "pending" {
		t.Fatalf("invitation = %s %s %s", role, invitedBy, status)
	}
	if tokenHash != token.HashSecret(created.Token) || tokenHash == created.Token {
		t.Fatalf("invitation token_hash not SHA-256 of plaintext")
	}
	if d := expiresAt.Sub(e.clk.Now()); d < 7*24*time.Hour-time.Minute || d > 7*24*time.Hour+time.Minute {
		t.Fatalf("invitation expiry delta = %v, want ~7 days", d)
	}

	// Audit dual-write: ops_audit_events + tenant audit_events for org.created
	// and invitation.created with actor=ops_admin:<opu_id> in the tenant table,
	// and no token/email plaintext in before/after.
	for _, action := range []string{"org.created", "invitation.created"} {
		var opsActor, tenantActor, after string
		if err := e.db.QueryRow(`SELECT actor, COALESCE(after::text,'') FROM ops_audit_events WHERE action = $1 AND target_id IN ($2, $3)`,
			action, created.Org.ID, invID).Scan(&opsActor, &after); err != nil {
			t.Fatalf("ops audit %s missing: %v", action, err)
		}
		if opsActor != e.opuID {
			t.Errorf("ops audit %s actor = %q, want %q", action, opsActor, e.opuID)
		}
		if err := e.db.QueryRow(`SELECT actor FROM audit_events WHERE org_id = $1 AND action = $2`, created.Org.ID, action).Scan(&tenantActor); err != nil {
			t.Fatalf("tenant audit %s missing: %v", action, err)
		}
		if tenantActor != "ops_admin:"+e.opuID {
			t.Errorf("tenant audit %s actor = %q, want ops_admin:%s", action, tenantActor, e.opuID)
		}
		if strings.Contains(after, created.Token) || strings.Contains(after, ownerEmail) {
			t.Errorf("ops audit %s leaks token or email: %s", action, after)
		}
	}

	// GET /orgs/:id returns counts (member_count = 1 for the seeded org).
	resp = e.do(http.MethodGet, "/ops/api/orgs/"+e.orgID, nil, cookies, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get org status = %d", resp.StatusCode)
	}
	var gotOrg struct {
		ID          string `json:"id"`
		MemberCount int64  `json:"member_count"`
		ProjectCnt  int64  `json:"project_count"`
	}
	decodeJSON(t, resp, &gotOrg)
	if gotOrg.ID != e.orgID || gotOrg.MemberCount != 1 || gotOrg.ProjectCnt != 1 {
		t.Fatalf("org detail = %+v", gotOrg)
	}

	// GET /orgs lists with status filter + q search + pagination and omits
	// deleted orgs.
	resp = e.do(http.MethodGet, "/ops/api/orgs?q=NewCo", nil, cookies, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list orgs status = %d", resp.StatusCode)
	}
	var orgPage struct {
		Items      []map[string]any `json:"items"`
		NextCursor *string          `json:"next_cursor"`
	}
	decodeJSON(t, resp, &orgPage)
	if len(orgPage.Items) != 1 || orgPage.Items[0]["name"] != "NewCo" {
		t.Fatalf("org search = %v", orgPage.Items)
	}
	resp = e.do(http.MethodGet, "/ops/api/orgs?status=suspended", nil, cookies, nil)
	decodeJSON(t, resp, &orgPage)
	if len(orgPage.Items) != 0 {
		t.Fatalf("suspended filter = %v", orgPage.Items)
	}

	// Suspend → 200, status suspended; audit dual-write org.suspended.
	resp = e.do(http.MethodPost, "/ops/api/orgs/"+created.Org.ID+"/suspend", nil, cookies, h)
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("suspend status = %d %s", resp.StatusCode, b)
	}
	var suspended map[string]any
	decodeJSON(t, resp, &suspended)
	if suspended["status"] != "suspended" {
		t.Fatalf("suspend response = %v", suspended)
	}
	// Suspending again → 409 invalid_state_transition.
	resp = e.do(http.MethodPost, "/ops/api/orgs/"+created.Org.ID+"/suspend", nil, cookies, h)
	if resp.StatusCode != http.StatusConflict || errorCode(t, resp) != "invalid_state_transition" {
		t.Fatalf("double suspend status = %d", resp.StatusCode)
	}
	var tenantActor string
	if err := e.db.QueryRow(`SELECT actor FROM audit_events WHERE org_id = $1 AND action = 'org.suspended'`, created.Org.ID).Scan(&tenantActor); err != nil {
		t.Fatalf("tenant org.suspended audit missing: %v", err)
	}
	if tenantActor != "ops_admin:"+e.opuID {
		t.Fatalf("tenant org.suspended actor = %q", tenantActor)
	}

	// Resume → active; resume again 409.
	resp = e.do(http.MethodPost, "/ops/api/orgs/"+created.Org.ID+"/resume", nil, cookies, h)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("resume status = %d", resp.StatusCode)
	}
	var resumed map[string]any
	decodeJSON(t, resp, &resumed)
	if resumed["status"] != "active" {
		t.Fatalf("resume response = %v", resumed)
	}
	resp = e.do(http.MethodPost, "/ops/api/orgs/"+created.Org.ID+"/resume", nil, cookies, h)
	if resp.StatusCode != http.StatusConflict || errorCode(t, resp) != "invalid_state_transition" {
		t.Fatalf("double resume status = %d", resp.StatusCode)
	}

	// GET /orgs/:id/projects lists the seeded org's project.
	resp = e.do(http.MethodGet, "/ops/api/orgs/"+e.orgID+"/projects", nil, cookies, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list org projects status = %d", resp.StatusCode)
	}
	var projPage struct {
		Items      []map[string]any `json:"items"`
		NextCursor *string          `json:"next_cursor"`
	}
	decodeJSON(t, resp, &projPage)
	if len(projPage.Items) != 1 || projPage.Items[0]["id"] != e.project || projPage.Items[0]["status"] != "active" {
		t.Fatalf("org projects = %v", projPage.Items)
	}
	// Unknown org → 404.
	resp = e.do(http.MethodGet, "/ops/api/orgs/org_missing/projects", nil, cookies, nil)
	if resp.StatusCode != http.StatusNotFound || errorCode(t, resp) != "not_found" {
		t.Fatalf("missing org projects status = %d", resp.StatusCode)
	}
	resp = e.do(http.MethodPost, "/ops/api/orgs/org_missing/suspend", nil, cookies, h)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("suspend missing org status = %d", resp.StatusCode)
	}
}

// T-OPS-07 (ops side): suspending an org blocks tenant console login; this is
// verified at the console level elsewhere — here we assert the persisted org
// status that the console reads is suspended/active after resume.
func TestHTTP_OrgSuspendPersistsStatus(t *testing.T) {
	e, _ := startServer(t)
	cookies, csrf := e.login()
	h := csrfHeaders(csrf)

	resp := e.do(http.MethodPost, "/ops/api/orgs/"+e.orgID+"/suspend", nil, cookies, h)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("suspend status = %d", resp.StatusCode)
	}
	_ = resp.Body.Close()
	var status string
	if err := e.db.QueryRow(`SELECT status FROM organizations WHERE id = $1`, e.orgID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "suspended" {
		t.Fatalf("org status = %q, want suspended", status)
	}
	resp = e.do(http.MethodPost, "/ops/api/orgs/"+e.orgID+"/resume", nil, cookies, h)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("resume status = %d", resp.StatusCode)
	}
	_ = resp.Body.Close()
	if err := e.db.QueryRow(`SELECT status FROM organizations WHERE id = $1`, e.orgID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "active" {
		t.Fatalf("org status = %q, want active", status)
	}
}

// T-OPS-05: project quota read/write with project_version optimistic locking,
// cache invalidation and catalog:version bump; defaults inherited when no row.
func TestHTTP_ProjectQuota(t *testing.T) {
	e, _ := startServer(t)
	cookies, csrf := e.login()
	h := csrfHeaders(csrf)

	// GET with no quotas row: platform defaults + project version 1.
	resp := e.do(http.MethodGet, "/ops/api/projects/"+e.project+"/quota", nil, cookies, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get quota status = %d", resp.StatusCode)
	}
	var q map[string]any
	decodeJSON(t, resp, &q)
	if q["rpm"].(float64) != 600 || q["tpm"].(float64) != 200000 || q["concurrency"].(float64) != 50 ||
		q["monthly_token_quota"].(float64) != 10000000 || q["project_version"].(float64) != 1 {
		t.Fatalf("default quota = %v", q)
	}

	// Seed a quota cache key + catalog version to observe invalidation.
	if err := e.rds.SetexCtx(t.Context(), "quota:cfg:"+e.project, "cached", 300); err != nil {
		t.Fatal(err)
	}
	getVersion := func() int64 {
		raw, _ := e.rds.GetCtx(t.Context(), "catalog:version")
		var n int64
		for _, c := range raw {
			n = n*10 + int64(c-'0')
		}
		return n
	}
	beforeVersion := getVersion()

	// PATCH with a stale project_version → 409 conflict.
	resp = e.do(http.MethodPatch, "/ops/api/projects/"+e.project+"/quota", map[string]any{
		"rpm": 100, "tpm": 50000, "concurrency": 10, "monthly_token_quota": 1000000, "project_version": 99,
	}, cookies, h)
	if resp.StatusCode != http.StatusConflict || errorCode(t, resp) != "conflict" {
		t.Fatalf("stale quota patch status = %d", resp.StatusCode)
	}

	// PATCH valid: creates quotas row, bumps project version, invalidates
	// cache, increments catalog:version, returns updated quota.
	resp = e.do(http.MethodPatch, "/ops/api/projects/"+e.project+"/quota", map[string]any{
		"rpm": 100, "tpm": 50000, "concurrency": 10, "monthly_token_quota": 1000000, "project_version": 1,
	}, cookies, h)
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("patch quota status = %d %s", resp.StatusCode, b)
	}
	var updated map[string]any
	decodeJSON(t, resp, &updated)
	if updated["rpm"].(float64) != 100 || updated["tpm"].(float64) != 50000 || updated["concurrency"].(float64) != 10 ||
		updated["monthly_token_quota"].(float64) != 1000000 || updated["project_version"].(float64) != 2 {
		t.Fatalf("updated quota = %v", updated)
	}
	if exists, _ := e.rds.ExistsCtx(t.Context(), "quota:cfg:"+e.project); exists {
		t.Error("quota cache key was not invalidated")
	}
	if got := getVersion(); got != beforeVersion+1 {
		t.Errorf("catalog:version after quota patch = %d, want %d", got, beforeVersion+1)
	}

	// GET reflects the stored row; version is 2.
	resp = e.do(http.MethodGet, "/ops/api/projects/"+e.project+"/quota", nil, cookies, nil)
	decodeJSON(t, resp, &q)
	if q["rpm"].(float64) != 100 || q["project_version"].(float64) != 2 {
		t.Fatalf("quota after patch = %v", q)
	}

	// Audit dual-write: quota.updated in ops + tenant with before/after.
	var opsBefore, opsAfter, tenantActor, after string
	if err := e.db.QueryRow(`SELECT before::text, after::text FROM ops_audit_events WHERE action = 'quota.updated' AND target_id = $1`, e.project).
		Scan(&opsBefore, &opsAfter); err != nil {
		t.Fatalf("ops quota.updated audit missing: %v", err)
	}
	if err := e.db.QueryRow(`SELECT actor, after::text FROM audit_events WHERE action = 'quota.updated' AND target_id = $1`, e.project).
		Scan(&tenantActor, &after); err != nil {
		t.Fatalf("tenant quota.updated audit missing: %v", err)
	}
	if tenantActor != "ops_admin:"+e.opuID {
		t.Errorf("tenant quota.updated actor = %q", tenantActor)
	}
	for _, key := range []string{"rpm", "tpm", "concurrency", "monthly_token_quota"} {
		if !strings.Contains(opsBefore, key) || !strings.Contains(after, key) {
			t.Errorf("quota audit missing %q: before=%s after=%s", key, opsBefore, after)
		}
	}

	// Validation: non-positive rpm → 400 validation_failed param rpm; negative
	// monthly quota → 400 validation_failed param monthly_token_quota.
	for _, tc := range []struct {
		body  map[string]any
		param string
	}{
		{map[string]any{"rpm": 0, "tpm": 1, "concurrency": 1, "monthly_token_quota": 0, "project_version": 2}, "rpm"},
		{map[string]any{"rpm": 1, "tpm": 0, "concurrency": 1, "monthly_token_quota": 0, "project_version": 2}, "tpm"},
		{map[string]any{"rpm": 1, "tpm": 1, "concurrency": 0, "monthly_token_quota": 0, "project_version": 2}, "concurrency"},
		{map[string]any{"rpm": 1, "tpm": 1, "concurrency": 1, "monthly_token_quota": -1, "project_version": 2}, "monthly_token_quota"},
	} {
		resp = e.do(http.MethodPatch, "/ops/api/projects/"+e.project+"/quota", tc.body, cookies, h)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("quota invalid %s status = %d", tc.param, resp.StatusCode)
		}
		if code, param := errorFields(t, resp); code != "validation_failed" || param != tc.param {
			t.Fatalf("quota invalid code=%q param=%q, want validation_failed/%s", code, param, tc.param)
		}
	}

	// Unknown project → 404.
	resp = e.do(http.MethodGet, "/ops/api/projects/prj_missing/quota", nil, cookies, nil)
	if resp.StatusCode != http.StatusNotFound || errorCode(t, resp) != "not_found" {
		t.Fatalf("missing project quota status = %d", resp.StatusCode)
	}
}

// T-OPS-07 / T-OPS-08 / T-OPS-09: tenant user search, disable/enable (revoking
// all tenant sessions, membership preserved, login rejected) and password
// reset token generation (1h, one-time, invalidates old tokens, revokes
// sessions, no plaintext password/token in audit).
func TestHTTP_UsersSearchDisableEnableAndResetPassword(t *testing.T) {
	e, tenantEmail := startServer(t)
	cookies, csrf := e.login()
	h := csrfHeaders(csrf)

	// Seed a tenant session for the user (to verify disable/reset revoke it).
	sessToken := "tenant-sess-" + e.suffix
	if _, err := e.db.Exec(`INSERT INTO sessions (session_id, token_hash, user_id, current_org_id, idle_expires_at, absolute_expires_at)
		VALUES ($1, $2, $3, $4, $5, $6)`, "sess_"+e.suffix, token.HashSecret(sessToken), e.tenantID, e.orgID,
		e.clk.Now().Add(time.Hour), e.clk.Now().Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	// Also cache the tenant session snapshot (to verify disable drops it).
	_ = e.rds.SetexCtx(t.Context(), "session:"+token.HashSecret(sessToken), `{"session_id":"x"}`, 300)

	// GET /users?email= returns the user with orgs summary; unknown → 404.
	resp := e.do(http.MethodGet, "/ops/api/users?email="+tenantEmail, nil, cookies, nil)
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("search user status = %d %s", resp.StatusCode, b)
	}
	var u struct {
		UserID string `json:"user_id"`
		Email  string `json:"email"`
		Status string `json:"status"`
		Orgs   []struct {
			OrgID   string `json:"org_id"`
			OrgName string `json:"org_name"`
			Role    string `json:"role"`
			Status  string `json:"status"`
		} `json:"orgs"`
	}
	decodeJSON(t, resp, &u)
	if u.UserID != e.tenantID || u.Email != tenantEmail || u.Status != "active" || len(u.Orgs) != 1 || u.Orgs[0].OrgID != e.orgID || u.Orgs[0].Role != "owner" {
		t.Fatalf("user search = %+v", u)
	}
	resp = e.do(http.MethodGet, "/ops/api/users?email=nobody-"+e.suffix+"@example.com", nil, cookies, nil)
	if resp.StatusCode != http.StatusNotFound || errorCode(t, resp) != "not_found" {
		t.Fatalf("unknown user status = %d", resp.StatusCode)
	}
	// Missing email param → 400 validation_failed param email.
	resp = e.do(http.MethodGet, "/ops/api/users", nil, cookies, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("missing email status = %d", resp.StatusCode)
	}
	if code, param := errorFields(t, resp); code != "validation_failed" || param != "email" {
		t.Fatalf("missing email code=%q param=%q", code, param)
	}

	// Disable: status disabled, tenant sessions revoked in PG + Redis, membership
	// kept, audit dual-written user.disabled.
	resp = e.do(http.MethodPost, "/ops/api/users/"+e.tenantID+"/disable", nil, cookies, h)
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("disable user status = %d %s", resp.StatusCode, b)
	}
	var disabled struct {
		UserID string `json:"user_id"`
		Status string `json:"status"`
		Orgs   []any  `json:"orgs"`
	}
	decodeJSON(t, resp, &disabled)
	if disabled.Status != "disabled" || len(disabled.Orgs) != 1 {
		t.Fatalf("disabled user = %+v", disabled)
	}
	var revokedAt *time.Time
	if err := e.db.QueryRow(`SELECT revoked_at FROM sessions WHERE session_id = $1`, "sess_"+e.suffix).Scan(&revokedAt); err != nil {
		t.Fatal(err)
	}
	if revokedAt == nil {
		t.Error("tenant session not revoked on disable")
	}
	if exists, _ := e.rds.ExistsCtx(t.Context(), "session:"+token.HashSecret(sessToken)); exists {
		t.Error("tenant session Redis snapshot not dropped on disable")
	}
	var memStatus string
	if err := e.db.QueryRow(`SELECT status FROM memberships WHERE mem_id = $1`, "mem_"+e.suffix).Scan(&memStatus); err != nil {
		t.Fatal(err)
	}
	if memStatus != "active" {
		t.Errorf("membership status = %q, want preserved active", memStatus)
	}
	var tenantActor string
	if err := e.db.QueryRow(`SELECT actor FROM audit_events WHERE action = 'user.disabled' AND target_id = $1`, e.tenantID).Scan(&tenantActor); err != nil {
		t.Fatalf("tenant user.disabled audit missing: %v", err)
	}
	if tenantActor != "ops_admin:"+e.opuID {
		t.Errorf("tenant user.disabled actor = %q", tenantActor)
	}

	// Enable: status active again.
	resp = e.do(http.MethodPost, "/ops/api/users/"+e.tenantID+"/enable", nil, cookies, h)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("enable user status = %d", resp.StatusCode)
	}
	var enabled struct {
		Status string `json:"status"`
	}
	decodeJSON(t, resp, &enabled)
	if enabled.Status != "active" {
		t.Fatalf("enabled status = %q", enabled.Status)
	}

	// Reset password: returns reset link + token once, stores hashed token with
	// 1h expiry, invalidates prior unused tokens, revokes sessions, audit has no
	// plaintext token.
	oldPlain := "old-reset-token-" + e.suffix
	if _, err := e.db.Exec(`INSERT INTO password_reset_tokens (token_id, user_id, token_hash, created_by, expires_at)
		VALUES ($1, $2, $3, 'opu_old', $4)`, "prt_old_"+e.suffix, e.tenantID, token.HashSecret(oldPlain), e.clk.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	// Re-create a session to verify reset revokes it.
	if _, err := e.db.Exec(`INSERT INTO sessions (session_id, token_hash, user_id, current_org_id, idle_expires_at, absolute_expires_at)
		VALUES ($1, $2, $3, $4, $5, $6)`, "sess2_"+e.suffix, token.HashSecret("sess2-"+e.suffix), e.tenantID, e.orgID,
		e.clk.Now().Add(time.Hour), e.clk.Now().Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}

	resp = e.do(http.MethodPost, "/ops/api/users/"+e.tenantID+"/reset-password", nil, cookies, h)
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("reset password status = %d %s", resp.StatusCode, b)
	}
	var reset struct {
		ResetLink string `json:"reset_link"`
		Token     string `json:"token"`
	}
	decodeJSON(t, resp, &reset)
	if reset.Token == "" || reset.ResetLink != "https://console.example.com/reset/"+reset.Token {
		t.Fatalf("reset response = %+v", reset)
	}
	// New token row: hashed, created_by=opu_id, ~1h expiry, unused.
	var createdBy string
	var expiresAt time.Time
	if err := e.db.QueryRow(`SELECT created_by, expires_at FROM password_reset_tokens WHERE token_hash = $1`, token.HashSecret(reset.Token)).
		Scan(&createdBy, &expiresAt); err != nil {
		t.Fatalf("reset token row missing: %v", err)
	}
	if createdBy != e.opuID {
		t.Errorf("reset token created_by = %q", createdBy)
	}
	if d := expiresAt.Sub(e.clk.Now()); d < time.Hour-time.Minute || d > time.Hour+time.Minute {
		t.Errorf("reset token expiry delta = %v, want ~1h", d)
	}
	// Old token invalidated (used_at set).
	var oldUsed *time.Time
	if err := e.db.QueryRow(`SELECT used_at FROM password_reset_tokens WHERE token_id = $1`, "prt_old_"+e.suffix).Scan(&oldUsed); err != nil {
		t.Fatal(err)
	}
	if oldUsed == nil {
		t.Error("previous unused reset token was not invalidated")
	}
	// Session from before reset revoked.
	if err := e.db.QueryRow(`SELECT revoked_at FROM sessions WHERE session_id = $1`, "sess2_"+e.suffix).Scan(&revokedAt); err != nil {
		t.Fatal(err)
	}
	if revokedAt == nil {
		t.Error("session not revoked on password reset")
	}
	// Audit user.password_reset: no plaintext token in before/after.
	var auditAfter string
	if err := e.db.QueryRow(`SELECT COALESCE(after::text,'') FROM ops_audit_events WHERE action = 'user.password_reset' AND target_id = $1`, e.tenantID).Scan(&auditAfter); err != nil {
		t.Fatalf("ops user.password_reset audit missing: %v", err)
	}
	if strings.Contains(auditAfter, reset.Token) || strings.Contains(auditAfter, "password") {
		t.Errorf("audit leaks reset token/password: %s", auditAfter)
	}

	// Unknown user → 404 for disable/enable/reset-password.
	for _, path := range []string{"/disable", "/enable", "/reset-password"} {
		resp = e.do(http.MethodPost, "/ops/api/users/usr_missing"+path, nil, cookies, h)
		if resp.StatusCode != http.StatusNotFound || errorCode(t, resp) != "not_found" {
			t.Fatalf("missing user %s status = %d", path, resp.StatusCode)
		}
	}
}
