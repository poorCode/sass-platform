package org

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/access"
	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/audit"
	"github.com/poorCode/sass-platform/backend/internal/password"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
	"github.com/poorCode/sass-platform/backend/internal/tenant"
)

// PatchMemberInput is the input of PatchMember.
type PatchMemberInput struct {
	MemberID  string
	Role      string
	Password  string
	IP        string
	UserAgent string
}

// RemoveMemberInput is the input of RemoveMember.
type RemoveMemberInput struct {
	MemberID  string
	Password  string
	IP        string
	UserAgent string
}

// LeaveOrgInput is the input of LeaveOrg.
type LeaveOrgInput struct {
	IP        string
	UserAgent string
}

// lockOrgForUpdate locks the organization row inside tx. Member mutations on
// the same org serialize on this row so the last-owner invariant cannot be
// broken by concurrent demotions/removals/leaves (T-AUTH-06).
func lockOrgForUpdate(ctx context.Context, tx *sql.Tx, orgID string) error {
	var id string
	err := tx.QueryRowContext(ctx, `SELECT id FROM organizations WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`, orgID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return apperror.NotFound()
	}
	if err != nil {
		return fmt.Errorf("org: lock org: %w", err)
	}
	return nil
}

// countActiveOwners returns the number of active owner memberships in scope
// using the caller's transaction (tenant-scoped, ADR-0001).
func countActiveOwners(ctx context.Context, tx *sql.Tx, scope tenant.Scope) (int, error) {
	var n int
	err := tenant.NewScoped(tx, scope).QueryRow(ctx, `
		SELECT count(*) FROM memberships
		WHERE org_id = $1 AND role = 'owner' AND status = 'active' AND deleted_at IS NULL`).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("org: count active owners: %w", err)
	}
	return n, nil
}

// verifyCallerPassword verifies the caller's current password for sensitive
// operations (console-identity.md §7). A missing password is 400
// validation_failed (param password); a wrong one is 401 invalid_credentials.
func (s *Service) verifyCallerPassword(ctx context.Context, userID, pw string) error {
	if pw == "" {
		return apperror.ValidationFailed("password", "password is required")
	}
	var hash string
	err := s.db.QueryRowContext(ctx, `SELECT password_hash FROM users WHERE user_id = $1 AND deleted_at IS NULL`, userID).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return apperror.Unauthenticated()
	}
	if err != nil {
		return fmt.Errorf("org: load caller password: %w", err)
	}
	ok, verr := password.Verify(pw, hash)
	if verr != nil || !ok {
		return apperror.InvalidCredentials()
	}
	return nil
}

// activeMember is a locked membership row joined with its user.
type activeMember struct {
	MemID       string
	UserID      string
	Email       string
	Role        string
	Status      string
	UserStatus  string
	JoinedAt    time.Time
	LastLoginAt sql.NullTime
}

// lockActiveMember loads and locks the active membership memID within scope.
// Cross-org or removed/missing members are sql.ErrNoRows.
func lockActiveMember(ctx context.Context, tx *sql.Tx, scope tenant.Scope, memID string) (*activeMember, error) {
	var m activeMember
	scoped := tenant.NewScoped(tx, scope)
	err := scoped.QueryRow(ctx, `
		SELECT m.mem_id, m.user_id, u.email, m.role, m.status, u.status, m.joined_at, u.last_login_at
		FROM memberships m
		JOIN users u ON u.user_id = m.user_id
		WHERE m.org_id = $1 AND m.mem_id = $2 AND m.status = 'active' AND m.deleted_at IS NULL
		FOR UPDATE OF m`, memID).
		Scan(&m.MemID, &m.UserID, &m.Email, &m.Role, &m.Status, &m.UserStatus, &m.JoinedAt, &m.LastLoginAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("org: lock member: %w", err)
	}
	return &m, nil
}

func (m *activeMember) view(includeLastLogin bool) Member {
	status := m.Status
	if m.UserStatus == "disabled" {
		status = "disabled"
	}
	out := Member{
		ID: m.MemID, UserID: m.UserID, Email: m.Email, Role: m.Role, Status: status, JoinedAt: m.JoinedAt,
	}
	if includeLastLogin && m.LastLoginAt.Valid {
		t := m.LastLoginAt.Time
		out.LastLoginAt = &t
	}
	return out
}

// PatchMember changes a member's role (PATCH /members/:id; console-api.md §2.2,
// §3; console-identity.md §6):
//   - Owner/Admin may change non-Owner roles; granting or revoking the Owner
//     role (including changing any Owner's role) is Owner-only;
//   - demoting an Owner requires the caller's current password;
//   - the last active Owner cannot be demoted (409 last_owner);
//   - target is resolved within the session's org (cross-org -> 404);
//   - writes member.role_changed audit with before/after {role, status}.
func (s *Service) PatchMember(ctx context.Context, sess *auth.Session, in PatchMemberInput) (*Member, error) {
	_, callerRole, err := access.RequirePermission(ctx, s.db, sess, rbac.MemberManage)
	if err != nil {
		return nil, err
	}
	if !rbac.IsValidRole(in.Role) {
		return nil, apperror.ValidationFailed("role", "role is invalid")
	}
	scope, err := access.ScopeFor(sess)
	if err != nil {
		return nil, err
	}
	now := s.clk.Now()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("org: patch member begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := lockOrgForUpdate(ctx, tx, sess.CurrentOrgID); err != nil {
		return nil, err
	}
	target, err := lockActiveMember(ctx, tx, scope, in.MemberID)
	if err != nil {
		return nil, err
	}
	if target == nil {
		return nil, apperror.NotFound()
	}
	// Owner role changes (grant or revoke) are Owner-only.
	if (target.Role == rbac.RoleOwner || in.Role == rbac.RoleOwner) && callerRole != rbac.RoleOwner {
		return nil, apperror.Forbidden()
	}
	// Demoting an Owner (revoking the Owner role) requires the caller's
	// current password (console-identity §7).
	if target.Role == rbac.RoleOwner && in.Role != rbac.RoleOwner {
		if err := s.verifyCallerPassword(ctx, sess.UserID, in.Password); err != nil {
			return nil, err
		}
	}
	if target.Role == in.Role {
		// No change: return the current member unchanged and write no audit.
		return ptrMember(target.view(rbac.CanSeeLastLogin(callerRole))), nil
	}
	if target.Role == rbac.RoleOwner {
		n, cerr := countActiveOwners(ctx, tx, scope)
		if cerr != nil {
			return nil, cerr
		}
		if n <= 1 {
			return nil, apperror.New("last_owner", "")
		}
	}
	if _, err := tenant.NewScoped(tx, scope).Exec(ctx, `
		UPDATE memberships SET role = $2, updated_at = $3
		WHERE org_id = $1 AND mem_id = $4`, in.Role, now, in.MemberID); err != nil {
		return nil, fmt.Errorf("org: patch member update: %w", err)
	}
	if err := s.audit.WriteTenantTx(ctx, tx, scope, audit.Event{
		Actor: sess.UserID, Action: "member.role_changed", TargetType: "member", TargetID: in.MemberID,
		Before: map[string]any{"role": target.Role, "status": target.Status},
		After:  map[string]any{"role": in.Role, "status": target.Status},
		IP:     in.IP, UserAgent: in.UserAgent,
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("org: patch member commit: %w", err)
	}
	target.Role = in.Role
	return ptrMember(target.view(rbac.CanSeeLastLogin(callerRole))), nil
}

// RemoveMember removes a member from the session's org (DELETE /members/:id):
//   - Owner/Admin may remove non-Owner members; removing an Owner is
//     Owner-only;
//   - requires the caller's current password (console-identity §7);
//   - the last active Owner cannot be removed (409 last_owner);
//   - the membership row is set status='removed' (soft delete via deleted_at)
//     so the user can be re-invited later (console-identity §6);
//   - writes member.removed audit with before/after {role, status}.
func (s *Service) RemoveMember(ctx context.Context, sess *auth.Session, in RemoveMemberInput) error {
	_, callerRole, err := access.RequirePermission(ctx, s.db, sess, rbac.MemberManage)
	if err != nil {
		return err
	}
	scope, err := access.ScopeFor(sess)
	if err != nil {
		return err
	}
	now := s.clk.Now()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("org: remove member begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := lockOrgForUpdate(ctx, tx, sess.CurrentOrgID); err != nil {
		return err
	}
	target, err := lockActiveMember(ctx, tx, scope, in.MemberID)
	if err != nil {
		return err
	}
	if target == nil {
		return apperror.NotFound()
	}
	if target.Role == rbac.RoleOwner && callerRole != rbac.RoleOwner {
		return apperror.Forbidden()
	}
	if err := s.verifyCallerPassword(ctx, sess.UserID, in.Password); err != nil {
		return err
	}
	if target.Role == rbac.RoleOwner {
		n, cerr := countActiveOwners(ctx, tx, scope)
		if cerr != nil {
			return cerr
		}
		if n <= 1 {
			return apperror.New("last_owner", "")
		}
	}
	if _, err := tenant.NewScoped(tx, scope).Exec(ctx, `
		UPDATE memberships SET status = 'removed', deleted_at = $2, updated_at = $2
		WHERE org_id = $1 AND mem_id = $3`, now, in.MemberID); err != nil {
		return fmt.Errorf("org: remove member update: %w", err)
	}
	if err := s.audit.WriteTenantTx(ctx, tx, scope, audit.Event{
		Actor: sess.UserID, Action: "member.removed", TargetType: "member", TargetID: in.MemberID,
		Before: map[string]any{"role": target.Role, "status": target.Status},
		After:  map[string]any{"role": target.Role, "status": "removed"},
		IP:     in.IP, UserAgent: in.UserAgent,
	}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("org: remove member commit: %w", err)
	}
	// Membership status is part of the gateway's cached auth decision for the
	// member's Personal API Key: evict it so access fails immediately (ADR-0023).
	s.invalidateMemberPersonalKeyAuthCache(ctx, sess.CurrentOrgID, target.UserID)
	return nil
}

// LeaveOrg lets the caller leave the session's current org (POST
// /members/leave): any role may leave, the last active Owner is rejected with
// 409 last_owner, the membership becomes removed and member.left is audited.
func (s *Service) LeaveOrg(ctx context.Context, sess *auth.Session, in LeaveOrgInput) error {
	callerMemID, callerRole, err := access.RequirePermission(ctx, s.db, sess, rbac.SelfManage)
	if err != nil {
		return err
	}
	scope, err := access.ScopeFor(sess)
	if err != nil {
		return err
	}
	now := s.clk.Now()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("org: leave org begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := lockOrgForUpdate(ctx, tx, sess.CurrentOrgID); err != nil {
		return err
	}
	if callerRole == rbac.RoleOwner {
		n, cerr := countActiveOwners(ctx, tx, scope)
		if cerr != nil {
			return cerr
		}
		if n <= 1 {
			return apperror.New("last_owner", "")
		}
	}
	if _, err := tenant.NewScoped(tx, scope).Exec(ctx, `
		UPDATE memberships SET status = 'removed', deleted_at = $2, updated_at = $2
		WHERE org_id = $1 AND mem_id = $3`, now, callerMemID); err != nil {
		return fmt.Errorf("org: leave org update: %w", err)
	}
	if err := s.audit.WriteTenantTx(ctx, tx, scope, audit.Event{
		Actor: sess.UserID, Action: "member.left", TargetType: "member", TargetID: callerMemID,
		Before: map[string]any{"role": callerRole, "status": "active"},
		After:  map[string]any{"role": callerRole, "status": "removed"},
		IP:     in.IP, UserAgent: in.UserAgent,
	}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("org: leave org commit: %w", err)
	}
	// Evict the leaver's Personal API Key auth-cache entry immediately (ADR-0023).
	s.invalidateMemberPersonalKeyAuthCache(ctx, sess.CurrentOrgID, sess.UserID)
	return nil
}

func ptrMember(m Member) *Member { return &m }
