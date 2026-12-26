package server_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/password"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
)

// login performs POST /console/api/auth/login and returns session cookies and
// the CSRF token (fails the test unless 200).
func (e *env) login(email, pw string) ([]*http.Cookie, string) {
	e.t.Helper()
	resp := e.do(http.MethodPost, "/console/api/auth/login", map[string]string{"email": email, "password": pw}, nil, nil)
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		e.t.Fatalf("login %s status = %d %s", email, resp.StatusCode, b)
	}
	var body struct {
		CSRFToken string `json:"csrf_token"`
	}
	decodeJSON(e.t, resp, &body)
	if body.CSRFToken == "" {
		e.t.Fatal("login response missing csrf_token")
	}
	return resp.Cookies(), body.CSRFToken
}

// seedUser inserts a user + active membership in e.orgID and returns the
// membership ID.
func (e *env) seedUser(userID, memID, email, role string) {
	e.t.Helper()
	hash, err := password.Hash(e.pw)
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO users (user_id, email, password_hash, status) VALUES ($1, $2, $3, 'active')`, userID, email, hash); err != nil {
		e.t.Fatalf("seed user: %v", err)
	}
	if _, err := e.db.Exec(`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ($1, $2, $3, $4, 'active')`, memID, userID, e.orgID, role); err != nil {
		e.t.Fatalf("seed membership: %v", err)
	}
}

func (e *env) doJSON(method, path string, body any, cookies []*http.Cookie, csrf string) (*http.Response, []byte) {
	e.t.Helper()
	var headers map[string]string
	if csrf != "" {
		headers = map[string]string{"X-CSRF-Token": csrf}
	}
	resp := e.do(method, path, body, cookies, headers)
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatalf("read %s %s: %v", method, path, err)
	}
	return resp, b
}

// assertGoldenError compares the error envelope body to a golden fixture
// (normalising the volatile request_id), returning the parsed envelope.
func assertGoldenError(t *testing.T, body []byte, fixture string) map[string]any {
	t.Helper()
	golden, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "golden", "console", fixture))
	if err != nil {
		t.Fatalf("read golden %s: %v", fixture, err)
	}
	var live, want map[string]any
	if err := json.Unmarshal(body, &live); err != nil {
		t.Fatalf("live body not JSON: %s (%v)", body, err)
	}
	if err := json.Unmarshal(golden, &want); err != nil {
		t.Fatal(err)
	}
	liveErr, ok := live["error"].(map[string]any)
	if !ok {
		t.Fatalf("live body has no error object: %s", body)
	}
	wantErr := want["error"].(map[string]any)
	if rid, _ := liveErr["request_id"].(string); rid == "" {
		t.Error("live request_id is empty")
	}
	for _, k := range []string{"message", "type", "param", "code"} {
		if liveErr[k] != wantErr[k] {
			t.Errorf("error.%s = %v, want golden %v", k, liveErr[k], wantErr[k])
		}
	}
	if len(liveErr) != len(wantErr) {
		t.Errorf("error keys = %v, want same as golden %v", liveErr, wantErr)
	}
	return liveErr
}

// T-AUTH-06 / console-api §2.2, §3: org read/rename, member list with
// last_login_at visibility, and RBAC 403 forbidden over HTTP.
func TestHTTP_OrgMembersInvitations(t *testing.T) {
	e, _ := startServer(t)
	e.seedUser("usr_dev_http", "mem_dev_http", "dev-http@example.com", rbac.RoleDeveloper)
	e.seedUser("usr_viewer_http", "mem_viewer_http", "viewer-http@example.com", rbac.RoleViewer)
	if _, err := e.db.Exec(`UPDATE users SET last_login_at = $1 WHERE user_id = $2`, time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), "usr_dev_http"); err != nil {
		t.Fatal(err)
	}
	ownerCookies, ownerCSRF := e.login(e.email, e.pw)
	viewerCookies, viewerCSRF := e.login("viewer-http@example.com", e.pw)
	devCookies, devCSRF := e.login("dev-http@example.com", e.pw)

	// GET /org: all roles may read.
	resp, body := e.doJSON(http.MethodGet, "/console/api/org", nil, viewerCookies, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /org as viewer status = %d %s", resp.StatusCode, body)
	}
	var orgItem map[string]any
	if err := json.Unmarshal(body, &orgItem); err != nil {
		t.Fatal(err)
	}
	if orgItem["id"] != e.orgID || orgItem["name"] != "Acme" || orgItem["status"] != "active" {
		t.Fatalf("GET /org = %v", orgItem)
	}
	if _, ok := orgItem["created_at"].(string); !ok {
		t.Errorf("GET /org missing created_at: %v", orgItem)
	}

	// PATCH /org as viewer: 403 forbidden, golden envelope.
	resp, body = e.doJSON(http.MethodPatch, "/console/api/org", map[string]string{"name": "Nope"}, viewerCookies, viewerCSRF)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("PATCH /org as viewer status = %d %s", resp.StatusCode, body)
	}
	assertGoldenError(t, body, "error_envelope_403_forbidden.json")

	// PATCH /org as owner: 200, updated org object; audit written.
	resp, body = e.doJSON(http.MethodPatch, "/console/api/org", map[string]string{"name": "Acme Renamed"}, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH /org as owner status = %d %s", resp.StatusCode, body)
	}
	if err := json.Unmarshal(body, &orgItem); err != nil {
		t.Fatal(err)
	}
	if orgItem["name"] != "Acme Renamed" || orgItem["id"] != e.orgID {
		t.Fatalf("PATCH /org response = %v", orgItem)
	}
	var auditCount int
	if err := e.db.QueryRow(`SELECT count(*) FROM audit_events WHERE org_id = $1 AND action = 'org.renamed'`, e.orgID).Scan(&auditCount); err != nil || auditCount != 1 {
		t.Fatalf("org.renamed audit count = %d (err %v)", auditCount, err)
	}

	// GET /members: owner sees last_login_at on the developer; viewer/developer
	// get the field omitted (T-AUD-09).
	for _, tc := range []struct {
		name    string
		cookies []*http.Cookie
		see     bool
	}{
		{"owner", ownerCookies, true},
		{"developer", devCookies, false},
		{"viewer", viewerCookies, false},
	} {
		resp, body = e.doJSON(http.MethodGet, "/console/api/members?limit=50", nil, tc.cookies, "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /members as %s status = %d %s", tc.name, resp.StatusCode, body)
		}
		var raw struct {
			Items []map[string]any `json:"items"`
			Next  *string          `json:"next_cursor"`
		}
		if err := json.Unmarshal(body, &raw); err != nil {
			t.Fatal(err)
		}
		if len(raw.Items) != 3 || raw.Next != nil {
			t.Fatalf("%s: members = %v", tc.name, raw)
		}
		for _, it := range raw.Items {
			_, hasLastLogin := it["last_login_at"]
			if hasLastLogin != tc.see {
				t.Errorf("%s: member %v last_login_at present=%v, want %v", tc.name, it["email"], hasLastLogin, tc.see)
			}
			if it["id"] == "mem_dev_http" && tc.see {
				if ts, _ := it["last_login_at"].(string); ts == "" {
					t.Errorf("owner: dev last_login_at empty: %v", it["last_login_at"])
				}
			}
			if it["email"] == "" || it["user_id"] == "" || it["role"] == "" || it["status"] != "active" || it["joined_at"] == "" {
				t.Errorf("%s: member item incomplete: %v", tc.name, it)
			}
		}
	}

	// Live RBAC: demote the developer in the DB (no re-login). The developer's
	// existing session no longer sees last_login_at on GET /members and gets
	// 403 forbidden on PATCH /members/:id.
	if _, err := e.db.Exec(`UPDATE memberships SET role = 'viewer' WHERE mem_id = 'mem_dev_http'`); err != nil {
		t.Fatal(err)
	}
	resp, body = e.doJSON(http.MethodGet, "/console/api/members", nil, devCookies, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /members after demotion status = %d %s", resp.StatusCode, body)
	}
	var raw struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatal(err)
	}
	for _, it := range raw.Items {
		if _, has := it["last_login_at"]; has {
			t.Errorf("after demotion to viewer, last_login_at present on %v", it["email"])
		}
	}
	resp, body = e.doJSON(http.MethodPatch, "/console/api/members/mem_viewer_http", map[string]string{"role": "admin"}, devCookies, devCSRF)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("demoted member PATCH /members status = %d %s", resp.StatusCode, body)
	}
	assertGoldenError(t, body, "error_envelope_403_forbidden.json")
}

// T-AUTH-06: invitation lifecycle over HTTP: create (201, one-time token),
// list, resend (rotate, max 3), revoke, accept (new account + existing
// account), one pending per org+email, and the invite_expired / conflict /
// last_owner golden envelopes.
func TestHTTP_InvitationAndMemberLifecycle(t *testing.T) {
	e, _ := startServer(t)
	ownerCookies, ownerCSRF := e.login(e.email, e.pw)

	// Accept the seeded invitation first (invitee-<suffix>@example.com) to
	// obtain a second member account via /auth/accept-invite.
	resp, body := e.doJSON(http.MethodPost, "/console/api/auth/accept-invite", map[string]string{
		"token": e.invTok, "password": "brand-new-password-123",
	}, nil, "")
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		t.Fatalf("accept invite status = %d %s", resp.StatusCode, body)
	}
	var accBody struct {
		CurrentOrg map[string]any `json:"current_org"`
		Role       string         `json:"role"`
	}
	if err := json.Unmarshal(body, &accBody); err != nil {
		t.Fatal(err)
	}
	if accBody.CurrentOrg["id"] != e.orgID || accBody.Role != "developer" {
		t.Fatalf("accept invite body = %+v", accBody)
	}
	var inviteeEmail string
	if err := e.db.QueryRow(`SELECT email FROM invitations WHERE inv_id = 'inv_http_1'`).Scan(&inviteeEmail); err != nil {
		t.Fatal(err)
	}

	// Re-using the accepted token: 409 invite_expired matching the golden fixture.
	resp, body = e.doJSON(http.MethodPost, "/console/api/auth/accept-invite", map[string]string{
		"token": e.invTok, "password": "brand-new-password-123",
	}, nil, "")
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("reuse invite status = %d %s", resp.StatusCode, body)
	}
	assertGoldenError(t, body, "error_envelope_409_invite_expired.json")

	// Create invitation: 201 with invitation, invite_link and one-time token.
	resp, body = e.doJSON(http.MethodPost, "/console/api/invitations", map[string]string{
		"email": "invitee2-" + strings.Split(e.email, "@")[0] + "@example.com", "role": "admin",
	}, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create invitation status = %d %s", resp.StatusCode, body)
	}
	var created struct {
		Invitation map[string]any `json:"invitation"`
		InviteLink string         `json:"invite_link"`
		Token      string         `json:"token"`
	}
	if err := json.Unmarshal(body, &created); err != nil {
		t.Fatal(err)
	}
	if created.Token == "" || !strings.HasSuffix(created.InviteLink, "/invite/"+created.Token) {
		t.Fatalf("created invitation = %+v", created)
	}
	// Response shape matches the golden fixture: same key sets at every level
	// (values are dynamic: real IDs/token/timestamps).
	assertInvitationCreatedShape(t, body)
	invID, _ := created.Invitation["id"].(string)
	if !strings.HasPrefix(invID, "inv_") || created.Invitation["status"] != "pending" || created.Invitation["role"] != "admin" || created.Invitation["invited_by"] != e.userID {
		t.Fatalf("created invitation item = %v", created.Invitation)
	}
	expiresStr, _ := created.Invitation["expires_at"].(string)
	expiresAt, err := time.Parse(time.RFC3339, expiresStr)
	if err != nil {
		t.Fatalf("expires_at %q: %v", expiresStr, err)
	}
	if d := time.Until(expiresAt); d < 6*24*time.Hour || d > 7*24*time.Hour+time.Minute {
		t.Fatalf("expires_at = %v (TTL %v), want ~7 days", expiresAt, d)
	}

	// Creating an invitation for an email that already has an active membership
	// -> 409 conflict golden envelope.
	resp, body = e.doJSON(http.MethodPost, "/console/api/invitations", map[string]string{
		"email": e.email, "role": "viewer",
	}, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("create invitation for member status = %d %s", resp.StatusCode, body)
	}
	assertGoldenError(t, body, "error_envelope_409_conflict.json")

	// Re-inviting the same pending email overwrites the pending row (rotated token,
	// resend_count 1) and returns 201.
	resp, body = e.doJSON(http.MethodPost, "/console/api/invitations", map[string]string{
		"email": created.Invitation["email"].(string), "role": "admin",
	}, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("re-invite status = %d %s", resp.StatusCode, body)
	}
	var reinvite struct {
		Invitation map[string]any `json:"invitation"`
		Token      string         `json:"token"`
	}
	if err := json.Unmarshal(body, &reinvite); err != nil {
		t.Fatal(err)
	}
	if reinvite.Invitation["id"] != invID || reinvite.Token == created.Token {
		t.Fatalf("re-invite did not rotate pending invitation: %+v", reinvite)
	}

	// Resend twice more reaches the 3-resend cap; the 4th is 409 conflict.
	var lastToken = reinvite.Token
	for i := 0; i < 2; i++ {
		resp, body = e.doJSON(http.MethodPost, "/console/api/invitations/"+invID+"/resend", nil, ownerCookies, ownerCSRF)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("resend %d status = %d %s", i+1, resp.StatusCode, body)
		}
		var res struct {
			Token string `json:"token"`
		}
		if err := json.Unmarshal(body, &res); err != nil {
			t.Fatal(err)
		}
		if res.Token == "" || res.Token == lastToken {
			t.Fatalf("resend %d did not rotate token", i+1)
		}
		lastToken = res.Token
	}
	resp, body = e.doJSON(http.MethodPost, "/console/api/invitations/"+invID+"/resend", nil, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("4th resend status = %d %s", resp.StatusCode, body)
	}
	assertGoldenError(t, body, "error_envelope_409_conflict.json")

	// GET /invitations lists invitations with the documented fields.
	resp, body = e.doJSON(http.MethodGet, "/console/api/invitations", nil, ownerCookies, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list invitations status = %d %s", resp.StatusCode, body)
	}
	var invList struct {
		Items      []map[string]any `json:"items"`
		NextCursor *string          `json:"next_cursor"`
	}
	if err := json.Unmarshal(body, &invList); err != nil {
		t.Fatal(err)
	}
	if len(invList.Items) != 2 || invList.NextCursor != nil {
		t.Fatalf("invitations list = %+v", invList)
	}
	for _, it := range invList.Items {
		for _, k := range []string{"id", "email", "role", "status", "expires_at", "invited_by", "created_at"} {
			if _, ok := it[k]; !ok {
				t.Errorf("invitation item missing %q: %v", k, it)
			}
		}
	}

	// Accept the invitation with the final token as a new account.
	resp, body = e.doJSON(http.MethodPost, "/console/api/auth/accept-invite", map[string]string{
		"token": lastToken, "password": "another-strong-password-1",
	}, nil, "")
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		t.Fatalf("accept second invitation status = %d %s", resp.StatusCode, body)
	}

	// Revoking an already-accepted invitation -> 409 invite_expired.
	resp, body = e.doJSON(http.MethodDelete, "/console/api/invitations/"+invID, nil, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("revoke accepted invitation status = %d %s", resp.StatusCode, body)
	}
	assertGoldenError(t, body, "error_envelope_409_invite_expired.json")

	// Create a fresh invitation and revoke it: 200 ok; re-revoke -> 409 invite_expired.
	resp, body = e.doJSON(http.MethodPost, "/console/api/invitations", map[string]string{
		"email": "revoke-me-" + strings.Split(e.email, "@")[0] + "@example.com", "role": "viewer",
	}, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create revocation invitation status = %d %s", resp.StatusCode, body)
	}
	var revCreated struct {
		Invitation struct {
			ID string `json:"id"`
		} `json:"invitation"`
	}
	if err := json.Unmarshal(body, &revCreated); err != nil {
		t.Fatal(err)
	}
	resp, body = e.doJSON(http.MethodDelete, "/console/api/invitations/"+revCreated.Invitation.ID, nil, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("revoke status = %d %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(http.MethodDelete, "/console/api/invitations/"+revCreated.Invitation.ID, nil, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("re-revoke status = %d %s", resp.StatusCode, body)
	}
	assertGoldenError(t, body, "error_envelope_409_invite_expired.json")
}

// T-AUTH-06 / console-identity §6: member role change, removal, leave, and the
// last_owner golden envelope.
func TestHTTP_MemberRoleChangeRemoveLeaveLastOwner(t *testing.T) {
	e, _ := startServer(t)
	e.seedUser("usr_admin_http", "mem_admin_http", "admin-http@example.com", rbac.RoleAdmin)
	e.seedUser("usr_dev_http", "mem_dev_http", "dev-http@example.com", rbac.RoleDeveloper)
	ownerCookies, ownerCSRF := e.login(e.email, e.pw)
	adminCookies, adminCSRF := e.login("admin-http@example.com", e.pw)

	// Last owner protection: owner demoting themselves with password -> 409 last_owner.
	resp, body := e.doJSON(http.MethodPatch, "/console/api/members/mem_http_1", map[string]string{
		"role": "admin", "password": e.pw,
	}, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("demote last owner status = %d %s", resp.StatusCode, body)
	}
	assertGoldenError(t, body, "error_envelope_409_last_owner.json")

	// Last owner leaving -> 409 last_owner.
	resp, body = e.doJSON(http.MethodPost, "/console/api/members/leave", nil, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("last owner leave status = %d %s", resp.StatusCode, body)
	}
	assertGoldenError(t, body, "error_envelope_409_last_owner.json")

	// Last owner removal by self -> 409 last_owner.
	resp, body = e.doJSON(http.MethodDelete, "/console/api/members/mem_http_1", map[string]string{
		"password": e.pw,
	}, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("remove last owner status = %d %s", resp.StatusCode, body)
	}
	assertGoldenError(t, body, "error_envelope_409_last_owner.json")

	// Admin cannot grant Owner (403 forbidden).
	resp, body = e.doJSON(http.MethodPatch, "/console/api/members/mem_dev_http", map[string]string{
		"role": "owner",
	}, adminCookies, adminCSRF)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("admin grant owner status = %d %s", resp.StatusCode, body)
	}
	assertGoldenError(t, body, "error_envelope_403_forbidden.json")

	// Admin changes non-owner role: developer -> viewer, returns updated member.
	resp, body = e.doJSON(http.MethodPatch, "/console/api/members/mem_dev_http", map[string]string{
		"role": "viewer",
	}, adminCookies, adminCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin patch member status = %d %s", resp.StatusCode, body)
	}
	var member map[string]any
	if err := json.Unmarshal(body, &member); err != nil {
		t.Fatal(err)
	}
	if member["id"] != "mem_dev_http" || member["role"] != "viewer" || member["status"] != "active" || member["email"] != "dev-http@example.com" {
		t.Fatalf("patched member = %v", member)
	}

	// Remove member requires password: missing -> 400 validation_failed param password.
	resp, body = e.doJSON(http.MethodDelete, "/console/api/members/mem_dev_http", map[string]string{}, adminCookies, adminCSRF)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("remove without password status = %d %s", resp.StatusCode, body)
	}
	var envErr struct {
		Error struct {
			Code  string  `json:"code"`
			Param *string `json:"param"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &envErr); err != nil {
		t.Fatal(err)
	}
	if envErr.Error.Code != "validation_failed" || envErr.Error.Param == nil || *envErr.Error.Param != "password" {
		t.Fatalf("remove without password envelope = %+v", envErr)
	}
	// Wrong password -> 401 invalid_credentials.
	resp, body = e.doJSON(http.MethodDelete, "/console/api/members/mem_dev_http", map[string]string{"password": "wrong-password-123"}, adminCookies, adminCSRF)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("remove wrong password status = %d %s", resp.StatusCode, body)
	}
	var wrongEnv struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &wrongEnv); err != nil || wrongEnv.Error.Code != "invalid_credentials" {
		t.Fatalf("remove wrong password code = %q (err %v)", wrongEnv.Error.Code, err)
	}
	// Correct password: 200 ok.
	resp, body = e.doJSON(http.MethodDelete, "/console/api/members/mem_dev_http", map[string]string{"password": e.pw}, adminCookies, adminCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("remove member status = %d %s", resp.StatusCode, body)
	}
	var st map[string]string
	if err := json.Unmarshal(body, &st); err != nil || st["status"] != "ok" {
		t.Fatalf("remove member body = %s", body)
	}

	// Owner promotes admin to Owner; then admin (now owner) can demote the
	// original owner with password; then the new sole owner cannot leave.
	resp, body = e.doJSON(http.MethodPatch, "/console/api/members/mem_admin_http", map[string]string{
		"role": "owner",
	}, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("promote admin to owner status = %d %s", resp.StatusCode, body)
	}
	// Admin's live role is now owner (no re-login needed): demote original owner.
	resp, body = e.doJSON(http.MethodPatch, "/console/api/members/mem_http_1", map[string]string{
		"role": "admin", "password": e.pw,
	}, adminCookies, adminCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("demote original owner status = %d %s", resp.StatusCode, body)
	}
	// New sole owner (admin) cannot leave.
	resp, body = e.doJSON(http.MethodPost, "/console/api/members/leave", nil, adminCookies, adminCSRF)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("sole owner leave status = %d %s", resp.StatusCode, body)
	}
	assertGoldenError(t, body, "error_envelope_409_last_owner.json")
	// Demoted original owner may leave.
	resp, body = e.doJSON(http.MethodPost, "/console/api/members/leave", nil, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("leave status = %d %s", resp.StatusCode, body)
	}
}

// Cross-org IDs are 404 not_found and never reveal existence; developer and
// viewer cannot manage members/invitations.
func TestHTTP_OrgCrossOrgNotFoundAndRoleGates(t *testing.T) {
	e, _ := startServer(t)
	e.seedUser("usr_dev_http", "mem_dev_http", "dev-http@example.com", rbac.RoleDeveloper)
	e.seedUser("usr_viewer_http", "mem_viewer_http", "viewer-http@example.com", rbac.RoleViewer)
	devCookies, devCSRF := e.login("dev-http@example.com", e.pw)
	viewerCookies, viewerCSRF := e.login("viewer-http@example.com", e.pw)

	// A member in another org.
	otherOrg := "org_01HTTPTESTORG0000000000999"
	if _, err := e.db.Exec(`INSERT INTO organizations (id, name, status) VALUES ($1, 'Other', 'active')`, otherOrg); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO users (user_id, email, password_hash, status) VALUES ('usr_other', 'other@example.com', 'x', 'active')`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ('mem_other', 'usr_other', $1, 'owner', 'active')`, otherOrg); err != nil {
		t.Fatal(err)
	}

	// Owner tries to patch/remove the cross-org member -> 404 not_found.
	ownerCookies, ownerCSRF := e.login(e.email, e.pw)
	resp, body := e.doJSON(http.MethodPatch, "/console/api/members/mem_other", map[string]string{"role": "viewer"}, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-org patch status = %d %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(http.MethodDelete, "/console/api/members/mem_other", map[string]string{"password": e.pw}, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-org delete status = %d %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(http.MethodPost, "/console/api/invitations/inv_other/resend", nil, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-org resend status = %d %s", resp.StatusCode, body)
	}

	// Developer and viewer cannot manage members/invitations/org.
	for _, tc := range []struct {
		name    string
		cookies []*http.Cookie
		csrf    string
	}{
		{"developer", devCookies, devCSRF},
		{"viewer", viewerCookies, viewerCSRF},
	} {
		resp, body = e.doJSON(http.MethodPost, "/console/api/invitations", map[string]string{"email": "x@example.com", "role": "viewer"}, tc.cookies, tc.csrf)
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s create invitation status = %d %s, want 403", tc.name, resp.StatusCode, body)
		}
		resp, body = e.doJSON(http.MethodDelete, "/console/api/invitations/inv_http_1", nil, tc.cookies, tc.csrf)
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s revoke invitation status = %d %s, want 403", tc.name, resp.StatusCode, body)
		}
		resp, body = e.doJSON(http.MethodPatch, "/console/api/org", map[string]string{"name": "x"}, tc.cookies, tc.csrf)
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s patch org status = %d %s, want 403", tc.name, resp.StatusCode, body)
		}
		// All roles may read invitations and leave.
		resp, body = e.doJSON(http.MethodGet, "/console/api/invitations", nil, tc.cookies, "")
		if resp.StatusCode != http.StatusOK {
			t.Errorf("%s list invitations status = %d %s, want 200", tc.name, resp.StatusCode, body)
		}
	}

	// Removed membership mid-session: the next request's RBAC check fails 403.
	if _, err := e.db.Exec(`UPDATE memberships SET status = 'removed', deleted_at = now() WHERE mem_id = 'mem_viewer_http'`); err != nil {
		t.Fatal(err)
	}
	resp, body = e.doJSON(http.MethodGet, "/console/api/org", nil, viewerCookies, "")
	// AuthMiddleware force-switches to another active membership or 401s; the
	// viewer has no other membership, so the session is invalid (401).
	if resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusForbidden {
		t.Fatalf("removed membership status = %d %s, want 401 or 403", resp.StatusCode, body)
	}
}

// T-AUTH-06: an existing account accepts an invitation while logged in; the
// session switches to the joined org with the invited role and the invite
// token becomes unusable.
func TestHTTP_AcceptInviteExistingAccountSwitchesOrg(t *testing.T) {
	e, _ := startServer(t)
	// An existing user whose only membership is in another org.
	otherOrg := "org_01HTTPTESTORG0000000000888"
	if _, err := e.db.Exec(`INSERT INTO organizations (id, name, status) VALUES ($1, 'Other', 'active')`, otherOrg); err != nil {
		t.Fatal(err)
	}
	e.seedUser("usr_existing", "mem_existing_other", "existing-http@example.com", rbac.RoleOwner)
	if _, err := e.db.Exec(`UPDATE memberships SET org_id = $1 WHERE mem_id = 'mem_existing_other'`, otherOrg); err != nil {
		t.Fatal(err)
	}
	cookies, csrf := e.login("existing-http@example.com", e.pw)

	// Owner of Acme invites the existing account.
	ownerCookies, ownerCSRF := e.login(e.email, e.pw)
	resp, body := e.doJSON(http.MethodPost, "/console/api/invitations", map[string]string{
		"email": "existing-http@example.com", "role": "admin",
	}, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create invitation status = %d %s", resp.StatusCode, body)
	}
	var created struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(body, &created); err != nil {
		t.Fatal(err)
	}

	// Accepting without the session cookie -> 401 unauthenticated.
	resp, body = e.doJSON(http.MethodPost, "/console/api/auth/accept-invite", map[string]string{"token": created.Token}, nil, "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("accept existing without session status = %d %s", resp.StatusCode, body)
	}

	// Accepting with the session cookie switches to Acme as admin.
	resp, body = e.doJSON(http.MethodPost, "/console/api/auth/accept-invite", map[string]string{"token": created.Token}, cookies, csrf)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		t.Fatalf("accept existing with session status = %d %s", resp.StatusCode, body)
	}
	var sess struct {
		CurrentOrg map[string]any   `json:"current_org"`
		Role       string           `json:"role"`
		Orgs       []map[string]any `json:"orgs"`
	}
	if err := json.Unmarshal(body, &sess); err != nil {
		t.Fatal(err)
	}
	if sess.CurrentOrg["id"] != e.orgID || sess.Role != "admin" || len(sess.Orgs) != 2 {
		t.Fatalf("accept existing session = %+v", sess)
	}
	// The same session cookie now acts in Acme.
	resp, body = e.doJSON(http.MethodGet, "/console/api/org", nil, cookies, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /org after accept status = %d %s", resp.StatusCode, body)
	}
	var orgItem map[string]any
	if err := json.Unmarshal(body, &orgItem); err != nil || orgItem["id"] != e.orgID {
		t.Fatalf("GET /org after accept = %s", body)
	}
	// Token is one-time: replaying it fails with invite_expired.
	resp, body = e.doJSON(http.MethodPost, "/console/api/auth/accept-invite", map[string]string{"token": created.Token}, cookies, csrf)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("replay accept status = %d %s", resp.StatusCode, body)
	}
	assertGoldenError(t, body, "error_envelope_409_invite_expired.json")
}

// assertInvitationCreatedShape compares the POST /invitations response shape
// (key sets at top level and inside "invitation") to the golden fixture.
func assertInvitationCreatedShape(t *testing.T, body []byte) {
	t.Helper()
	golden, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "golden", "console", "invitation_created.json"))
	if err != nil {
		t.Fatalf("read golden invitation_created.json: %v", err)
	}
	var live, want map[string]any
	if err := json.Unmarshal(body, &live); err != nil {
		t.Fatalf("live body not JSON: %s", body)
	}
	if err := json.Unmarshal(golden, &want); err != nil {
		t.Fatal(err)
	}
	if err := compareKeySets(live, want, "response"); err != nil {
		t.Error(err)
	}
	liveInv, _ := live["invitation"].(map[string]any)
	wantInv, _ := want["invitation"].(map[string]any)
	if err := compareKeySets(liveInv, wantInv, "invitation"); err != nil {
		t.Error(err)
	}
}

func compareKeySets(live, want map[string]any, label string) error {
	for k := range want {
		if _, ok := live[k]; !ok {
			return fmt.Errorf("%s missing key %q", label, k)
		}
	}
	for k := range live {
		if _, ok := want[k]; !ok {
			return fmt.Errorf("%s has unexpected key %q", label, k)
		}
	}
	return nil
}
