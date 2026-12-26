package auth_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/token"
)

func seedInvitationBy(t *testing.T, f *fixture, email, role, status, invitedBy string, expires time.Time) string {
	t.Helper()
	plain := "invite-token-" + strings.ToLower(ids.Real("inv_"))
	if _, err := f.db.Exec(`INSERT INTO invitations (inv_id, org_id, email, role, token_hash, invited_by, status, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		ids.Real("inv_"), f.org2, email, role, token.HashSecret(plain), invitedBy, status, expires); err != nil {
		t.Fatalf("seed invitation: %v", err)
	}
	return plain
}

// T-WEB-02: the invite page validates a token before showing the accept form:
// it exposes the org, inviter, role, lifecycle state and whether the invited
// email already has an account.
func TestPreviewInvitation_StatesAndHasAccount(t *testing.T) {
	t.Parallel()
	f := seedIdentity(t)
	ctx := context.Background()
	expires := f.clk.Now().Add(7 * 24 * time.Hour)

	// Pending invitation for an email with no account yet.
	newEmail := "newbie-" + strings.ToLower(ids.Real("n")) + "@example.com"
	pendingTok := seedInvitationBy(t, f, newEmail, "developer", "pending", "system", expires)
	p, err := f.svc.PreviewInvitation(ctx, pendingTok)
	if err != nil {
		t.Fatalf("PreviewInvitation pending: %v", err)
	}
	if p.Status != "pending" || p.OrgName != "Other" || p.Role != "developer" || p.Inviter != "system" ||
		p.Email != newEmail || p.HasAccount || !p.ExpiresAt.Equal(expires) {
		t.Fatalf("pending preview = %+v", p)
	}

	// Pending invitation for an email that already has an account, with a
	// user id as inviter (resolved to the inviter's email).
	existingTok := seedInvitationBy(t, f, f.email, "admin", "pending", f.user, expires)
	p, err = f.svc.PreviewInvitation(ctx, existingTok)
	if err != nil {
		t.Fatalf("PreviewInvitation existing: %v", err)
	}
	if p.Status != "pending" || !p.HasAccount || p.Inviter != f.email || p.Role != "admin" {
		t.Fatalf("existing preview = %+v", p)
	}

	// Expired pending invitation reports "expired".
	expiredTok := seedInvitationBy(t, f, "expired-"+strings.ToLower(ids.Real("n"))+"@example.com", "viewer", "pending", "system", f.clk.Now().Add(-time.Hour))
	if p, err = f.svc.PreviewInvitation(ctx, expiredTok); err != nil || p.Status != "expired" {
		t.Fatalf("expired preview = (%+v, %v)", p, err)
	}

	// Terminal states are reported as stored.
	for _, status := range []string{"revoked", "accepted"} {
		tok := seedInvitationBy(t, f, status+"-"+strings.ToLower(ids.Real("n"))+"@example.com", "viewer", status, "system", expires)
		p, err = f.svc.PreviewInvitation(ctx, tok)
		if err != nil || p.Status != status {
			t.Fatalf("%s preview = (%+v, %v)", status, p, err)
		}
	}

	// Unknown / empty tokens are "invalid" without any org details.
	for _, raw := range []string{"unknown-token", ""} {
		p, err = f.svc.PreviewInvitation(ctx, raw)
		if err != nil {
			t.Fatalf("PreviewInvitation(%q): %v", raw, err)
		}
		if p.Status != "invalid" || p.OrgName != "" || p.Email != "" || p.HasAccount {
			t.Fatalf("PreviewInvitation(%q) = %+v", raw, p)
		}
	}
}

func seedResetToken(t *testing.T, f *fixture, expires time.Time, usedAt *time.Time) string {
	t.Helper()
	plain := "reset-token-" + strings.ToLower(ids.Real("rst_"))
	if _, err := f.db.Exec(`INSERT INTO password_reset_tokens (token_id, user_id, token_hash, created_by, expires_at, used_at)
		VALUES ($1, $2, $3, 'opu_test', $4, $5)`,
		ids.Real("prt_"), f.user, token.HashSecret(plain), expires, usedAt); err != nil {
		t.Fatalf("seed reset token: %v", err)
	}
	return plain
}

// T-WEB-02/ops-console §4.4: the /reset/[token] page validates the token
// before showing the new-password form. Invalid, expired and used tokens are
// all reported as not valid (the endpoint never distinguishes why).
func TestValidateResetToken(t *testing.T) {
	t.Parallel()
	f := seedIdentity(t)
	ctx := context.Background()
	used := f.clk.Now().Add(-time.Minute)

	validTok := seedResetToken(t, f, f.clk.Now().Add(time.Hour), nil)
	expiredTok := seedResetToken(t, f, f.clk.Now().Add(-time.Minute), nil)
	usedTok := seedResetToken(t, f, f.clk.Now().Add(time.Hour), &used)

	cases := []struct {
		name string
		tok  string
		want bool
	}{
		{"valid", validTok, true},
		{"expired", expiredTok, false},
		{"used", usedTok, false},
		{"unknown", "unknown-reset-token", false},
		{"empty", "", false},
	}
	for _, tc := range cases {
		got, err := f.svc.ValidateResetToken(ctx, tc.tok)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got != tc.want {
			t.Errorf("%s: ValidateResetToken = %v, want %v", tc.name, got, tc.want)
		}
	}
}
