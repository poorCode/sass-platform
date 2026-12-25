package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/token"
)

// InvitationPreview is the public, unauthenticated view of an invitation
// token rendered by the /invite/[token] page before the invitee accepts
// (docs/architecture/console-ia.md §5.8). It never exposes the token hash or
// the invited email beyond what the invitation itself binds.
type InvitationPreview struct {
	// Status is the effective state: "pending", "expired", "revoked",
	// "accepted", or "invalid" for unknown/empty tokens.
	Status     string
	OrgName    string
	Inviter    string
	Role       string
	Email      string
	HasAccount bool
	ExpiresAt  time.Time
}

// PreviewInvitation resolves an invitation token into the data the accept page
// needs: the organization name, inviter (email or "system" for platform
// provisioning), role, effective lifecycle status, and whether an account for
// the invited email already exists (an existing account must log in first;
// docs/architecture/console-identity.md §2). Unknown tokens return
// Status="invalid" rather than an error so the page can render its status view.
func (s *Service) PreviewInvitation(ctx context.Context, tokenPlain string) (*InvitationPreview, error) {
	if tokenPlain == "" {
		return &InvitationPreview{Status: "invalid"}, nil
	}
	var orgID, orgName, email, role, status, invitedBy string
	var expiresAt time.Time
	err := s.db.QueryRowContext(ctx, `
		SELECT i.org_id, COALESCE(o.name, ''), i.email, i.role, i.status, i.invited_by, i.expires_at
		FROM invitations i
		LEFT JOIN organizations o ON o.id = i.org_id
		WHERE i.token_hash = $1`, token.HashSecret(tokenPlain)).
		Scan(&orgID, &orgName, &email, &role, &status, &invitedBy, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return &InvitationPreview{Status: "invalid"}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("preview invitation: lookup: %w", err)
	}

	effective := status
	if status == "pending" && !expiresAt.After(s.clk.Now()) {
		effective = "expired"
	}

	inviter := invitedBy
	if inviter != "system" && inviter != "" {
		var inviterEmail string
		if ierr := s.db.QueryRowContext(ctx, `SELECT email FROM users WHERE user_id = $1`, invitedBy).Scan(&inviterEmail); ierr == nil {
			inviter = inviterEmail
		}
	}

	var existingUserID string
	herr := s.db.QueryRowContext(ctx, `SELECT user_id FROM users WHERE email = $1 AND deleted_at IS NULL`, email).Scan(&existingUserID)
	hasAccount := herr == nil
	if herr != nil && !errors.Is(herr, sql.ErrNoRows) {
		return nil, fmt.Errorf("preview invitation: lookup user: %w", herr)
	}

	return &InvitationPreview{
		Status:     effective,
		OrgName:    orgName,
		Inviter:    inviter,
		Role:       role,
		Email:      email,
		HasAccount: hasAccount,
		ExpiresAt:  expiresAt,
	}, nil
}

// ValidateResetToken reports whether a one-time password reset token is usable
// (exists, unused and unexpired). Invalid, expired and used tokens are all
// reported as not valid: the unauthenticated reset flow never distinguishes
// them (docs/architecture/ops-console.md §4.4).
func (s *Service) ValidateResetToken(ctx context.Context, tokenPlain string) (bool, error) {
	if tokenPlain == "" {
		return false, nil
	}
	var expiresAt time.Time
	var usedAt sql.NullTime
	err := s.db.QueryRowContext(ctx, `SELECT expires_at, used_at FROM password_reset_tokens WHERE token_hash = $1`, token.HashSecret(tokenPlain)).
		Scan(&expiresAt, &usedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("validate reset token: %w", err)
	}
	return !usedAt.Valid && expiresAt.After(s.clk.Now()), nil
}
