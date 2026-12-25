package server_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/token"
)

// T-WEB-02: the public invite preview endpoint backs the /invite/[token] page.
// It requires no session and no CSRF header, and reports the org, inviter,
// role and lifecycle status for the token.
func TestHTTP_InvitationPreviewIsPublicAndReportsStatus(t *testing.T) {
	e, invTok := startServer(t)

	// Pending invitation for an email with no account.
	resp := e.do(http.MethodGet, "/console/api/auth/invitations/"+invTok, nil, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("preview status = %d", resp.StatusCode)
	}
	var p struct {
		Status     string `json:"status"`
		OrgName    string `json:"org_name"`
		Inviter    string `json:"inviter"`
		Role       string `json:"role"`
		Email      string `json:"email"`
		HasAccount bool   `json:"has_account"`
		ExpiresAt  string `json:"expires_at"`
	}
	decodeJSON(t, resp, &p)
	if p.Status != "pending" || p.OrgName != "Acme" || p.Inviter != "system" || p.Role != "developer" || p.HasAccount || p.Email == "" || p.ExpiresAt == "" {
		t.Fatalf("preview = %+v", p)
	}

	// Unknown token: 200 with status "invalid" (no error leak).
	resp = e.do(http.MethodGet, "/console/api/auth/invitations/unknown-token", nil, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unknown preview status = %d", resp.StatusCode)
	}
	decodeJSON(t, resp, &p)
	if p.Status != "invalid" || p.OrgName != "" || p.Email != "" {
		t.Fatalf("unknown preview = %+v", p)
	}

	// Revoked invitation reports status revoked.
	revTok := "revoked-invite-token-" + strings.ToLower(ids.Real("r_"))
	if _, err := e.db.Exec(`INSERT INTO invitations (inv_id, org_id, email, role, token_hash, invited_by, status, expires_at)
		VALUES ($1, $2, $3, 'viewer', $4, 'system', 'revoked', $5)`,
		ids.Real("inv_"), e.orgID, "revoked-"+strings.ToLower(ids.Real("x"))+"@example.com", token.HashSecret(revTok), time.Now().UTC().Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	resp = e.do(http.MethodGet, "/console/api/auth/invitations/"+revTok, nil, nil, nil)
	decodeJSON(t, resp, &p)
	if p.Status != "revoked" {
		t.Fatalf("revoked preview = %+v", p)
	}
}

// The reset-token validation endpoint is public (no session/CSRF) and reports
// valid=false for unknown/expired/used tokens without distinguishing them.
func TestHTTP_ValidateResetTokenIsPublic(t *testing.T) {
	e, _ := startServer(t)

	plain := "reset-token-" + strings.ToLower(ids.Real("rst_"))
	if _, err := e.db.Exec(`INSERT INTO password_reset_tokens (token_id, user_id, token_hash, created_by, expires_at)
		VALUES ($1, $2, $3, 'opu_test', $4)`,
		ids.Real("prt_"), e.userID, token.HashSecret(plain), time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		tok   string
		valid bool
	}{
		{plain, true},
		{"unknown-reset-token", false},
	} {
		resp := e.do(http.MethodGet, "/console/api/auth/reset-password/"+tc.tok, nil, nil, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("validate %q status = %d", tc.tok, resp.StatusCode)
		}
		var v struct {
			Valid bool `json:"valid"`
		}
		decodeJSON(t, resp, &v)
		if v.Valid != tc.valid {
			t.Errorf("validate %q valid = %v, want %v", tc.tok, v.Valid, tc.valid)
		}
	}
}
