package org

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/audit"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/pagination"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
	"github.com/poorCode/sass-platform/backend/internal/tenant"
	"github.com/poorCode/sass-platform/backend/internal/token"
)

const (
	// inviteTTL is the default invitation lifetime (docs/architecture/console-identity.md §2).
	inviteTTL = 7 * 24 * time.Hour
	// maxInviteResends is the maximum number of token resends per invitation
	// (console-identity.md §2, T-AUTH-06).
	maxInviteResends = 3
)

// Invitation is the invitation view (GET /invitations, POST /invitations).
type Invitation struct {
	ID        string
	Email     string
	Role      string
	Status    string
	ExpiresAt time.Time
	InvitedBy string
	CreatedAt time.Time
}

// CreateInvitationInput is the input of CreateInvitation.
type CreateInvitationInput struct {
	Email     string
	Role      string
	IP        string
	UserAgent string
}

// CreateInvitationOutput is the response of CreateInvitation and
// ResendInvitation: the invitation plus the one-time plaintext token and link
// (shown only once; only the SHA-256 hash is stored).
type CreateInvitationOutput struct {
	Invitation Invitation
	Token      string
	InviteLink string
}

// ResendInvitationInput is the input of ResendInvitation.
type ResendInvitationInput struct {
	InvitationID string
	IP           string
	UserAgent    string
}

// RevokeInvitationInput is the input of RevokeInvitation.
type RevokeInvitationInput struct {
	InvitationID string
	IP           string
	UserAgent    string
}

// ListInvitationsInput is the input of ListInvitations.
type ListInvitationsInput struct {
	Limit  int
	Cursor string
}

// InvitationPage is one cursor-paginated page of invitations.
type InvitationPage struct {
	Items      []Invitation
	NextCursor *string
}

// inviteLink builds the console invitation URL for the plaintext token.
func (s *Service) inviteLink(plaintext string) string {
	return s.cfg.SiteOrigin + "/invite/" + plaintext
}

// normalizeEmail lowercases and trims an email address.
func normalizeEmail(e string) string {
	return strings.ToLower(strings.TrimSpace(e))
}

// validEmail reports whether e is a syntactically valid single email address.
func validEmail(e string) bool {
	if e == "" || strings.ContainsAny(e, " \t\r\n") {
		return false
	}
	addr, err := mail.ParseAddress(e)
	if err != nil || addr.Address != e {
		return false
	}
	at := strings.LastIndexByte(e, '@')
	return at > 0 && at < len(e)-1
}

func invitationFromParts(id, email, role, status string, expiresAt time.Time, invitedBy string, createdAt time.Time) Invitation {
	return Invitation{
		ID: id, Email: email, Role: role, Status: status,
		ExpiresAt: expiresAt, InvitedBy: invitedBy, CreatedAt: createdAt,
	}
}

// CreateInvitation creates a pending invitation (POST /invitations) or
// re-invites an email that already has a pending invitation (overwriting the
// token, subject to the 3-resend limit; console-identity §2):
//   - Owner/Admin may invite non-Owner roles; inviting a new Owner is
//     Owner-only (OwnerManage);
//   - email is normalised lowercase; an email already holding an active
//     membership in the org is 409 conflict;
//   - same org+email has at most one pending invitation
//     (invitations_org_email_pending_idx), so a repeat request rotates the
//     pending row's token/expiry/role and increments resend_count;
//   - default expiry is 7 days; only the SHA-256 token hash is stored;
//   - writes invitation.created / invitation.resent audit with masked email,
//     role, status, expires_at (never the token or hash).
func (s *Service) CreateInvitation(ctx context.Context, sess *auth.Session, in CreateInvitationInput) (*CreateInvitationOutput, error) {
	_, callerRole, err := s.requirePermission(ctx, sess, rbac.MemberManage)
	if err != nil {
		return nil, err
	}
	if !rbac.IsValidRole(in.Role) {
		return nil, apperror.ValidationFailed("role", "role is invalid")
	}
	if in.Role == rbac.RoleOwner && !rbac.Can(callerRole, rbac.OwnerManage) {
		return nil, apperror.Forbidden()
	}
	email := normalizeEmail(in.Email)
	if !validEmail(email) {
		return nil, apperror.ValidationFailed("email", "email must be a valid email address")
	}
	scope, err := scopeFor(sess)
	if err != nil {
		return nil, err
	}
	now := s.clk.Now()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("org: create invitation begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := lockOrgForUpdate(ctx, tx, sess.CurrentOrgID); err != nil {
		return nil, err
	}
	// An email that already has an active membership cannot be invited again.
	scoped := tenant.NewScoped(tx, scope)
	var activeMem string
	err = scoped.QueryRow(ctx, `
		SELECT m.mem_id FROM memberships m
		JOIN users u ON u.user_id = m.user_id
		WHERE m.org_id = $1 AND u.email = $2 AND u.deleted_at IS NULL
		  AND m.status = 'active' AND m.deleted_at IS NULL`, email).Scan(&activeMem)
	if err == nil {
		return nil, apperror.Conflict("")
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("org: create invitation membership check: %w", err)
	}

	var existingID, existingStatus, existingRole, existingInvitedBy string
	var existingResendCount int
	var existingExpiresAt, existingCreatedAt time.Time
	err = scoped.QueryRow(ctx, `
		SELECT inv_id, status, role, invited_by, resend_count, expires_at, created_at
		FROM invitations
		WHERE org_id = $1 AND email = $2 AND status = 'pending'
		FOR UPDATE`, email).
		Scan(&existingID, &existingStatus, &existingRole, &existingInvitedBy, &existingResendCount, &existingExpiresAt, &existingCreatedAt)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("org: create invitation pending check: %w", err)
	}

	if err == nil {
		// Pending invitation exists: re-inviting resends / overwrites the token.
		// Overwriting a pending Owner invitation is Owner-only, like resending.
		if existingRole == rbac.RoleOwner && !rbac.Can(callerRole, rbac.OwnerManage) {
			return nil, apperror.Forbidden()
		}
		if existingResendCount >= maxInviteResends {
			return nil, apperror.Conflict("")
		}
		plain, hash := token.GenerateInviteToken()
		expiresAt := now.Add(inviteTTL)
		if _, err := scoped.Exec(ctx, `
			UPDATE invitations
			SET token_hash = $2, role = $3, expires_at = $4, resend_count = resend_count + 1, updated_at = $5
			WHERE org_id = $1 AND inv_id = $6`, hash, in.Role, expiresAt, now, existingID); err != nil {
			return nil, fmt.Errorf("org: create invitation overwrite: %w", err)
		}
		if err := s.audit.WriteTenantTx(ctx, tx, scope, audit.Event{
			Actor: sess.UserID, Action: "invitation.resent", TargetType: "invitation", TargetID: existingID,
			Before: map[string]any{
				"email": email, "role": existingRole, "status": "pending",
				"expires_at": existingExpiresAt.UTC().Format(time.RFC3339),
			},
			After: map[string]any{
				"email": email, "role": in.Role, "status": "pending",
				"expires_at": expiresAt.UTC().Format(time.RFC3339),
			},
			IP: in.IP, UserAgent: in.UserAgent,
		}); err != nil {
			return nil, err
		}
		if err := tx.Commit(); err != nil {
			return nil, fmt.Errorf("org: create invitation commit: %w", err)
		}
		return &CreateInvitationOutput{
			Invitation: invitationFromParts(existingID, email, in.Role, "pending", expiresAt, existingInvitedBy, existingCreatedAt),
			Token:      plain,
			InviteLink: s.inviteLink(plain),
		}, nil
	}

	// No pending invitation: create a fresh row.
	invID := ids.Real("inv_")
	plain, hash := token.GenerateInviteToken()
	expiresAt := now.Add(inviteTTL)
	if _, err := scoped.Exec(ctx, `
		INSERT INTO invitations
			(org_id, inv_id, email, role, token_hash, invited_by, status, expires_at, resend_count, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, 'pending', $7, 0, $8, $8)`,
		invID, email, in.Role, hash, sess.UserID, expiresAt, now); err != nil {
		if isUniqueViolation(err) {
			return nil, apperror.Conflict("")
		}
		return nil, fmt.Errorf("org: create invitation insert: %w", err)
	}
	if err := s.audit.WriteTenantTx(ctx, tx, scope, audit.Event{
		Actor: sess.UserID, Action: "invitation.created", TargetType: "invitation", TargetID: invID,
		After: map[string]any{
			"email": email, "role": in.Role, "status": "pending",
			"expires_at": expiresAt.UTC().Format(time.RFC3339),
		},
		IP: in.IP, UserAgent: in.UserAgent,
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("org: create invitation commit: %w", err)
	}
	return &CreateInvitationOutput{
		Invitation: invitationFromParts(invID, email, in.Role, "pending", expiresAt, sess.UserID, now),
		Token:      plain,
		InviteLink: s.inviteLink(plain),
	}, nil
}

// ResendInvitation rotates the token and refreshes the expiry of a pending
// invitation (POST /invitations/:id/resend):
//   - Owner/Admin; resending an Owner-role invitation is Owner-only;
//   - cross-org / unknown -> 404 not_found;
//   - non-pending (accepted/revoked/expired) -> 409 invite_expired;
//   - at most 3 resends per invitation -> 409 conflict;
//   - writes invitation.resent audit with before/after expires_at (never the
//     token or hash) and returns the new plaintext token once.
func (s *Service) ResendInvitation(ctx context.Context, sess *auth.Session, in ResendInvitationInput) (*CreateInvitationOutput, error) {
	_, callerRole, err := s.requirePermission(ctx, sess, rbac.MemberManage)
	if err != nil {
		return nil, err
	}
	scope, err := scopeFor(sess)
	if err != nil {
		return nil, err
	}
	now := s.clk.Now()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("org: resend invitation begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	scoped := tenant.NewScoped(tx, scope)
	var email, role, status, invitedBy string
	var expiresAt, createdAt time.Time
	var resendCount int
	err = scoped.QueryRow(ctx, `
		SELECT email, role, status, expires_at, invited_by, created_at, resend_count
		FROM invitations
		WHERE org_id = $1 AND inv_id = $2
		FOR UPDATE`, in.InvitationID).
		Scan(&email, &role, &status, &expiresAt, &invitedBy, &createdAt, &resendCount)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NotFound()
	}
	if err != nil {
		return nil, fmt.Errorf("org: resend invitation lookup: %w", err)
	}
	if role == rbac.RoleOwner && !rbac.Can(callerRole, rbac.OwnerManage) {
		return nil, apperror.Forbidden()
	}
	if status != "pending" {
		return nil, apperror.New("invite_expired", "")
	}
	if resendCount >= maxInviteResends {
		return nil, apperror.Conflict("")
	}
	plain, hash := token.GenerateInviteToken()
	newExpiresAt := now.Add(inviteTTL)
	if _, err := scoped.Exec(ctx, `
		UPDATE invitations
		SET token_hash = $2, expires_at = $3, resend_count = resend_count + 1, updated_at = $4
		WHERE org_id = $1 AND inv_id = $5`, hash, newExpiresAt, now, in.InvitationID); err != nil {
		return nil, fmt.Errorf("org: resend invitation update: %w", err)
	}
	if err := s.audit.WriteTenantTx(ctx, tx, scope, audit.Event{
		Actor: sess.UserID, Action: "invitation.resent", TargetType: "invitation", TargetID: in.InvitationID,
		Before: map[string]any{
			"email": email, "role": role, "status": status,
			"expires_at": expiresAt.UTC().Format(time.RFC3339),
		},
		After: map[string]any{
			"email": email, "role": role, "status": "pending",
			"expires_at": newExpiresAt.UTC().Format(time.RFC3339),
		},
		IP: in.IP, UserAgent: in.UserAgent,
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("org: resend invitation commit: %w", err)
	}
	return &CreateInvitationOutput{
		Invitation: invitationFromParts(in.InvitationID, email, role, "pending", newExpiresAt, invitedBy, createdAt),
		Token:      plain,
		InviteLink: s.inviteLink(plain),
	}, nil
}

// RevokeInvitation revokes a pending invitation (DELETE /invitations/:id):
//   - Owner/Admin; revoking an Owner-role invitation is Owner-only;
//   - cross-org / unknown -> 404 not_found;
//   - non-pending (accepted/revoked/expired) -> 409 invite_expired;
//   - writes invitation.revoked audit with before/after {email, role, status,
//     expires_at}.
func (s *Service) RevokeInvitation(ctx context.Context, sess *auth.Session, in RevokeInvitationInput) error {
	_, callerRole, err := s.requirePermission(ctx, sess, rbac.MemberManage)
	if err != nil {
		return err
	}
	scope, err := scopeFor(sess)
	if err != nil {
		return err
	}
	now := s.clk.Now()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("org: revoke invitation begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	scoped := tenant.NewScoped(tx, scope)
	var email, role, status string
	var expiresAt time.Time
	err = scoped.QueryRow(ctx, `
		SELECT email, role, status, expires_at
		FROM invitations
		WHERE org_id = $1 AND inv_id = $2
		FOR UPDATE`, in.InvitationID).
		Scan(&email, &role, &status, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return apperror.NotFound()
	}
	if err != nil {
		return fmt.Errorf("org: revoke invitation lookup: %w", err)
	}
	if role == rbac.RoleOwner && !rbac.Can(callerRole, rbac.OwnerManage) {
		return apperror.Forbidden()
	}
	// A pending invitation whose time has passed is already dead: listing
	// reports it as expired, so revoking it is 409 invite_expired as well.
	if status != "pending" || !expiresAt.After(now) {
		return apperror.New("invite_expired", "")
	}
	if _, err := scoped.Exec(ctx, `
		UPDATE invitations SET status = 'revoked', updated_at = $2
		WHERE org_id = $1 AND inv_id = $3`, now, in.InvitationID); err != nil {
		return fmt.Errorf("org: revoke invitation update: %w", err)
	}
	if err := s.audit.WriteTenantTx(ctx, tx, scope, audit.Event{
		Actor: sess.UserID, Action: "invitation.revoked", TargetType: "invitation", TargetID: in.InvitationID,
		Before: map[string]any{
			"email": email, "role": role, "status": status,
			"expires_at": expiresAt.UTC().Format(time.RFC3339),
		},
		After: map[string]any{
			"email": email, "role": role, "status": "revoked",
			"expires_at": expiresAt.UTC().Format(time.RFC3339),
		},
		IP: in.IP, UserAgent: in.UserAgent,
	}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("org: revoke invitation commit: %w", err)
	}
	return nil
}

// ListInvitations returns the org's invitations (all statuses), newest first
// (created_at DESC, inv_id DESC), cursor-paginated; all roles may read.
// Pending invitations past their expiry are reported as 'expired'.
func (s *Service) ListInvitations(ctx context.Context, sess *auth.Session, in ListInvitationsInput) (*InvitationPage, error) {
	if _, _, err := s.requirePermission(ctx, sess, rbac.Read); err != nil {
		return nil, err
	}
	limit, err := parseLimit(in.Limit)
	if err != nil {
		return nil, err
	}
	var cursorCreated time.Time
	var cursorID string
	if in.Cursor != "" {
		raw, derr := pagination.DecodeCursor(in.Cursor)
		if derr != nil {
			return nil, apperror.ValidationFailed("cursor", "cursor is invalid")
		}
		cursorCreated, cursorID, derr = decodeTimeIDCursor(raw)
		if derr != nil {
			return nil, apperror.ValidationFailed("cursor", "cursor is invalid")
		}
	}
	scope, err := scopeFor(sess)
	if err != nil {
		return nil, err
	}
	now := s.clk.Now()
	scoped := tenant.NewScoped(s.db, scope)
	rows, err := scoped.Query(ctx, `
		SELECT inv_id, email, role, status, expires_at, invited_by, created_at
		FROM invitations
		WHERE org_id = $1
		  AND ($2::timestamptz IS NULL OR (created_at, inv_id) < ($2, $3))
		ORDER BY created_at DESC, inv_id DESC
		LIMIT $4`,
		nullableTime(cursorCreated), cursorID, limit+1)
	if err != nil {
		return nil, fmt.Errorf("org: list invitations: %w", err)
	}
	defer rows.Close()
	items := make([]Invitation, 0, limit)
	for rows.Next() {
		var it Invitation
		if err := rows.Scan(&it.ID, &it.Email, &it.Role, &it.Status, &it.ExpiresAt, &it.InvitedBy, &it.CreatedAt); err != nil {
			return nil, fmt.Errorf("org: scan invitation: %w", err)
		}
		if it.Status == "pending" && !it.ExpiresAt.After(now) {
			it.Status = "expired"
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("org: list invitations rows: %w", err)
	}
	var next *string
	if len(items) > limit {
		items = items[:limit]
		c := pagination.EncodeCursor(encodeTimeIDCursor(items[len(items)-1].CreatedAt, items[len(items)-1].ID))
		next = &c
	}
	return &InvitationPage{Items: items, NextCursor: next}, nil
}

// encodeTimeIDCursor encodes a (time, id) pagination key.
func encodeTimeIDCursor(t time.Time, id string) string {
	return t.UTC().Format(time.RFC3339Nano) + "|" + id
}

// decodeTimeIDCursor decodes a cursor produced by encodeTimeIDCursor.
func decodeTimeIDCursor(raw string) (time.Time, string, error) {
	i := strings.IndexByte(raw, '|')
	if i <= 0 || i == len(raw)-1 {
		return time.Time{}, "", fmt.Errorf("invalid cursor")
	}
	ts, err := time.Parse(time.RFC3339Nano, raw[:i])
	if err != nil {
		return time.Time{}, "", err
	}
	return ts, raw[i+1:], nil
}

// isUniqueViolation reports whether err is a PostgreSQL unique_violation
// (SQLSTATE 23505).
func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}
