package ops

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/apikey"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/audit"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/tenant"
	"github.com/poorCode/sass-platform/backend/internal/token"
	"github.com/zeromicro/go-zero/core/logx"
)

// TenantSessionCachePrefix is the tenant console session Redis key prefix
// (console auth session:<sha256>); ops user disable / password reset drops
// these snapshots so tenant sessions are revoked immediately.
const TenantSessionCachePrefix = "session:"

// UserOrg is one Membership summary shown with a user search result.
type UserOrg struct {
	OrgID   string
	OrgName string
	Role    string
	Status  string
}

// User is the ops view of a tenant User (ops-console §4.2, §4.4).
type User struct {
	UserID      string
	Email       string
	Status      string
	LastLoginAt *time.Time
	Orgs        []UserOrg
}

// ResetPasswordOutput is the one-time password reset response: the reset link
// and plaintext token are shown once and never stored.
type ResetPasswordOutput struct {
	ResetLink string
	Token     string
}

// SearchUser looks up one tenant User by exact email (case-insensitive
// normalised) and returns its status, last_login_at and membership summaries
// across all Organizations. Unknown email → 404 not_found.
func (s *Service) SearchUser(ctx context.Context, email string) (*User, error) {
	normalized := normalizeEmail(email)
	if normalized == "" || !strings.Contains(normalized, "@") {
		return nil, apperror.ValidationFailed("email", "email must be a valid email address")
	}
	var u User
	err := s.db.QueryRowContext(ctx, `SELECT user_id, email, status, last_login_at FROM users WHERE email = $1 AND deleted_at IS NULL`, normalized).
		Scan(&u.UserID, &u.Email, &u.Status, &u.LastLoginAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NotFound()
	}
	if err != nil {
		return nil, fmt.Errorf("ops search user: %w", err)
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT o.id, o.name, m.role, m.status FROM memberships m
		JOIN organizations o ON o.id = m.org_id
		WHERE m.user_id = $1 AND m.deleted_at IS NULL AND o.deleted_at IS NULL
		ORDER BY m.joined_at ASC, o.id ASC`, u.UserID)
	if err != nil {
		return nil, fmt.Errorf("ops search user: orgs: %w", err)
	}
	defer rows.Close()
	u.Orgs = []UserOrg{}
	for rows.Next() {
		var o UserOrg
		if err := rows.Scan(&o.OrgID, &o.OrgName, &o.Role, &o.Status); err != nil {
			return nil, err
		}
		u.Orgs = append(u.Orgs, o)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return &u, nil
}

// DisableUser sets a tenant User to disabled, revokes all tenant sessions
// across all Organizations and keeps memberships untouched (ops-console §4.2,
// T-OPS-07). Login is rejected while disabled. Audited as user.disabled in
// ops_audit_events and, when the user belongs to an Organization, dual-written
// to that Organization's audit_events (actor=ops_admin:<opu_id>).
func (s *Service) DisableUser(ctx context.Context, actor Actor, userID string) (*User, error) {
	return s.setUserStatus(ctx, actor, userID, "disabled", "user.disabled")
}

// EnableUser restores a disabled tenant User to active.
func (s *Service) EnableUser(ctx context.Context, actor Actor, userID string) (*User, error) {
	return s.setUserStatus(ctx, actor, userID, "active", "user.enabled")
}

func (s *Service) setUserStatus(ctx context.Context, actor Actor, userID, target, action string) (*User, error) {
	now := s.clk.Now()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("ops %s: begin: %w", action, err)
	}
	defer func() { _ = tx.Rollback() }()

	var email, current string
	var deletedAt sql.NullTime
	err = tx.QueryRowContext(ctx, `SELECT email, status, deleted_at FROM users WHERE user_id = $1 FOR UPDATE`, userID).
		Scan(&email, &current, &deletedAt)
	if errors.Is(err, sql.ErrNoRows) || deletedAt.Valid {
		return nil, apperror.NotFound()
	}
	if err != nil {
		return nil, fmt.Errorf("ops %s: load user: %w", action, err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE users SET status = $1, updated_at = $2 WHERE user_id = $3`, target, now, userID); err != nil {
		return nil, fmt.Errorf("ops %s: update user: %w", action, err)
	}
	var revokedHashes []string
	if target == "disabled" {
		// Revoke every tenant session of the user across all orgs (audit-and-privacy §1.4:
		// same transaction as the status change).
		rows, err := tx.QueryContext(ctx, `UPDATE sessions SET revoked_at = $1 WHERE user_id = $2 AND revoked_at IS NULL RETURNING token_hash`, now, userID)
		if err != nil {
			return nil, fmt.Errorf("ops %s: revoke sessions: %w", action, err)
		}
		for rows.Next() {
			var h string
			if err := rows.Scan(&h); err != nil {
				rows.Close()
				return nil, err
			}
			revokedHashes = append(revokedHashes, h)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}

	ev := audit.Event{
		Actor: actor.dualActor(), Action: action, TargetType: "user", TargetID: userID,
		Before: map[string]any{"status": current},
		After:  map[string]any{"status": target},
		IP:     actor.IP, UserAgent: actor.UserAgent, CreatedAt: now,
	}
	if err := s.writeUserAuditTx(ctx, tx, userID, ev); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("ops %s: commit: %w", action, err)
	}
	// Drop the tenant Redis session snapshots after commit so revocation is
	// immediate even with the Redis hot path (console auth falls back to PG on
	// a miss and sees revoked_at).
	s.dropTenantSessionCache(ctx, revokedHashes)
	// Personal API Key auth depends on User status (disabled -> 401
	// invalid_api_key, ADR-0023): evict all of the user's personal key cache
	// entries across every org so both disable and re-enable take effect
	// immediately.
	s.invalidateUserPersonalKeyAuthCache(ctx, userID)
	return s.SearchUser(ctx, email)
}

// ResetUserPassword generates a one-time password reset token (1 hour,
// SHA-256 only in password_reset_tokens, created_by=opu_id), invalidates the
// user's previous unused reset tokens, revokes all tenant sessions and returns
// the reset link + plaintext token once (ops-console §4.4, T-OPS-08). The ops
// admin never sees the user's new password. Audited as user.password_reset
// (after carries only status; never tokens/passwords).
func (s *Service) ResetUserPassword(ctx context.Context, actor Actor, userID string) (*ResetPasswordOutput, error) {
	now := s.clk.Now()
	tokenPlain, tokenHash := token.GenerateOpaqueToken()
	tokenID := ids.Real("prt_")
	expiresAt := now.Add(s.cfg.ResetTTL)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("ops reset user password: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var email, status string
	var deletedAt sql.NullTime
	err = tx.QueryRowContext(ctx, `SELECT email, status, deleted_at FROM users WHERE user_id = $1 FOR UPDATE`, userID).
		Scan(&email, &status, &deletedAt)
	if errors.Is(err, sql.ErrNoRows) || deletedAt.Valid {
		return nil, apperror.NotFound()
	}
	if err != nil {
		return nil, fmt.Errorf("ops reset user password: load user: %w", err)
	}

	// Invalidate the previous unused reset tokens (mark used so they can never
	// be consumed; console ResetPassword rejects used tokens).
	if _, err := tx.ExecContext(ctx, `UPDATE password_reset_tokens SET used_at = $1 WHERE user_id = $2 AND used_at IS NULL AND expires_at > $1`, now, userID); err != nil {
		return nil, fmt.Errorf("ops reset user password: invalidate old tokens: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO password_reset_tokens (token_id, user_id, token_hash, created_by, expires_at, created_at)
		VALUES ($1, $2, $3, $4, $5, $6)`, tokenID, userID, tokenHash, actor.opsActor(), expiresAt, now); err != nil {
		return nil, fmt.Errorf("ops reset user password: insert token: %w", err)
	}

	rows, err := tx.QueryContext(ctx, `UPDATE sessions SET revoked_at = $1 WHERE user_id = $2 AND revoked_at IS NULL RETURNING token_hash`, now, userID)
	if err != nil {
		return nil, fmt.Errorf("ops reset user password: revoke sessions: %w", err)
	}
	var revokedHashes []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			rows.Close()
			return nil, err
		}
		revokedHashes = append(revokedHashes, h)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	ev := audit.Event{
		Actor: actor.dualActor(), Action: "user.password_reset", TargetType: "user", TargetID: userID,
		After: map[string]any{"status": status},
		IP:    actor.IP, UserAgent: actor.UserAgent, CreatedAt: now,
	}
	if err := s.writeUserAuditTx(ctx, tx, userID, ev); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("ops reset user password: commit: %w", err)
	}
	s.dropTenantSessionCache(ctx, revokedHashes)
	return &ResetPasswordOutput{
		ResetLink: s.link("/reset/", tokenPlain),
		Token:     tokenPlain,
	}, nil
}

// writeUserAuditTx writes a user-affecting ops audit event. The event is
// always written to ops_audit_events; when the user belongs to at least one
// Organization it is also written to that Organization's audit_events with
// actor=ops_admin:<opu_id> (ops-console §4.6 dual write). The Organization is
// the user's first active membership, else any membership.
func (s *Service) writeUserAuditTx(ctx context.Context, tx *sql.Tx, userID string, ev audit.Event) error {
	orgID, hasOrg, err := userAuditOrg(ctx, tx, userID)
	if err != nil {
		return err
	}
	if !hasOrg {
		opsEv := ev
		opsEv.Actor = strings.TrimPrefix(ev.Actor, "ops_admin:")
		opsEv.OrgID = ""
		return s.audit.WriteOpsTx(ctx, tx, opsEv)
	}
	scope, serr := tenant.NewScope(orgID)
	if serr != nil {
		return serr
	}
	return s.audit.WriteTenantAndOpsTx(ctx, tx, scope, ev)
}

func userAuditOrg(ctx context.Context, tx *sql.Tx, userID string) (string, bool, error) {
	var orgID string
	err := tx.QueryRowContext(ctx, `SELECT org_id FROM memberships WHERE user_id = $1 AND deleted_at IS NULL
		ORDER BY (status = 'active') DESC, joined_at ASC, org_id ASC LIMIT 1`, userID).Scan(&orgID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("ops user audit org: %w", err)
	}
	return orgID, true, nil
}

// invalidateUserPersonalKeyAuthCache deletes the gateway auth-cache entries for
// every Personal API Key of the user across all Organizations (including
// revoked rows, so neither a stale positive nor negative entry survives).
func (s *Service) invalidateUserPersonalKeyAuthCache(ctx context.Context, userID string) {
	if s.rds == nil {
		return
	}
	rows, err := s.db.QueryContext(ctx, `SELECT key_hash FROM personal_api_keys WHERE user_id = $1`, userID)
	if err != nil {
		logx.WithContext(ctx).Errorf("ops: list personal key hashes for cache invalidation: %v", err)
		return
	}
	defer rows.Close()
	var hashes []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			logx.WithContext(ctx).Errorf("ops: scan personal key hash: %v", err)
			return
		}
		hashes = append(hashes, h)
	}
	if err := rows.Err(); err != nil {
		logx.WithContext(ctx).Errorf("ops: personal key hash rows: %v", err)
		return
	}
	if err := apikey.InvalidateAuthCache(ctx, s.rds, hashes...); err != nil {
		logx.WithContext(ctx).Errorf("ops: invalidate personal key auth cache: %v", err)
	}
}

func (s *Service) dropTenantSessionCache(ctx context.Context, hashes []string) {
	if s.rds == nil || len(hashes) == 0 {
		return
	}
	keys := make([]string, len(hashes))
	for i, h := range hashes {
		keys[i] = TenantSessionCachePrefix + h
	}
	if _, err := s.rds.DelCtx(ctx, keys...); err != nil {
		logx.WithContext(ctx).Errorf("ops: delete tenant session cache: %v", err)
	}
}
