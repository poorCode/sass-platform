// Package org implements the console organization, member membership and
// invitation business logic (docs/api/console-api.md §2.2, §3, §5, §7, §9;
// docs/architecture/console-identity.md §2, §6, §7;
// docs/operations/audit-and-privacy.md §1).
//
// Every operation reads the caller's live membership from the database (never
// a session snapshot) so role changes and member removals take effect
// immediately (T-ISO-04). All tenant rows are accessed through the
// tenant-scoped repository base (ADR-0001); organizations itself has no
// org_id column and is looked up by id. Every mutation writes its audit event
// in the same transaction (T-AUD-08).
package org

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/personalquota"
	"github.com/poorCode/sass-platform/backend/internal/apikey"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/audit"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
	"github.com/poorCode/sass-platform/backend/internal/tenant"
	"github.com/zeromicro/go-zero/core/logx"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// Config is the org service configuration.
type Config struct {
	// SiteOrigin is the console web origin used to build invitation links
	// (e.g. https://console.example.com/invite/<token>).
	SiteOrigin string
	// DefaultPersonalQuotaMicro is the platform default personal quota in
	// micro-pt; non-positive falls back to 200 pt (ADR-0023).
	DefaultPersonalQuotaMicro int64
}

// Org is the organization view (GET/PATCH /org).
type Org struct {
	ID        string
	Name      string
	Status    string
	CreatedAt time.Time
}

// RenameOrgInput is the input of RenameOrg.
type RenameOrgInput struct {
	Name      string
	IP        string
	UserAgent string
}

// Service implements the org / member / invitation use cases.
type Service struct {
	db            *sql.DB
	rds           *redis.Redis
	clk           clock.Clock
	cfg           Config
	audit         *audit.Writer
	personalQuota *personalquota.Service
}

// NewService creates the org Service. rds may be nil (gateway auth-cache
// invalidation on membership removal/leave becomes a no-op).
func NewService(db *sql.DB, rds *redis.Redis, clk clock.Clock, cfg Config) *Service {
	if clk == nil {
		clk = clock.System{}
	}
	cfg.SiteOrigin = strings.TrimRight(cfg.SiteOrigin, "/")
	return &Service{
		db: db, rds: rds, clk: clk, cfg: cfg, audit: audit.NewWriterWithNow(db, clk.Now),
		personalQuota: personalquota.NewService(db, clk, personalquota.Config{DefaultMonthlyPTMicro: cfg.DefaultPersonalQuotaMicro}),
	}
}

// invalidateMemberPersonalKeyAuthCache deletes the gateway auth-cache entries
// of every Personal API Key of (orgID, userID) after the commit. Membership
// status is part of the gateway's cached auth decision for personal keys
// (ADR-0023, data-plane-gateway §2), so a removed/left member's key must fail
// immediately rather than after the 60s positive TTL. A nil Redis client is a
// no-op; errors are logged (the business change is already committed).
func (s *Service) invalidateMemberPersonalKeyAuthCache(ctx context.Context, orgID, userID string) {
	if s.rds == nil {
		return
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT key_hash FROM personal_api_keys WHERE org_id = $1 AND user_id = $2`, orgID, userID)
	if err != nil {
		logx.WithContext(ctx).Errorf("org: list personal key hashes for cache invalidation: %v", err)
		return
	}
	defer rows.Close()
	var hashes []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			logx.WithContext(ctx).Errorf("org: scan personal key hash: %v", err)
			return
		}
		hashes = append(hashes, h)
	}
	if err := rows.Err(); err != nil {
		logx.WithContext(ctx).Errorf("org: personal key hash rows: %v", err)
		return
	}
	if err := apikey.InvalidateAuthCache(ctx, s.rds, hashes...); err != nil {
		logx.WithContext(ctx).Errorf("org: invalidate personal key auth cache: %v", err)
	}
}

// callerMembership loads the caller's live active membership in the session's
// current org. It returns 401 when there is no session and 403 forbidden when
// the user has no active membership in that org.
func (s *Service) callerMembership(ctx context.Context, sess *auth.Session) (memID, role string, err error) {
	if sess == nil || sess.UserID == "" || sess.CurrentOrgID == "" {
		return "", "", apperror.Unauthenticated()
	}
	scope, serr := tenant.NewScope(sess.CurrentOrgID)
	if serr != nil {
		return "", "", apperror.Unauthenticated()
	}
	err = tenant.NewScoped(s.db, scope).QueryRow(ctx, `
		SELECT mem_id, role FROM memberships
		WHERE org_id = $1 AND user_id = $2 AND status = 'active' AND deleted_at IS NULL`,
		sess.UserID).Scan(&memID, &role)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", apperror.Forbidden()
	}
	if err != nil {
		return "", "", fmt.Errorf("org: load caller membership: %w", err)
	}
	return memID, role, nil
}

// requirePermission loads the caller's live role and checks perm.
func (s *Service) requirePermission(ctx context.Context, sess *auth.Session, perm rbac.Permission) (memID, role string, err error) {
	memID, role, err = s.callerMembership(ctx, sess)
	if err != nil {
		return "", "", err
	}
	if !rbac.Can(role, perm) {
		return "", "", apperror.Forbidden()
	}
	return memID, role, nil
}

// scopeFor returns the tenant scope of the session's current org.
func scopeFor(sess *auth.Session) (tenant.Scope, error) {
	if sess == nil {
		return tenant.Scope{}, apperror.Unauthenticated()
	}
	scope, err := sess.Scope()
	if err != nil {
		return tenant.Scope{}, apperror.Unauthenticated()
	}
	return scope, nil
}

// ---------------------------------------------------------------------------
// GET /org, PATCH /org
// ---------------------------------------------------------------------------

// GetOrg returns the session's current organization.
func (s *Service) GetOrg(ctx context.Context, sess *auth.Session) (*Org, error) {
	if _, _, err := s.requirePermission(ctx, sess, rbac.Read); err != nil {
		return nil, err
	}
	return s.loadOrg(ctx, sess.CurrentOrgID)
}

func (s *Service) loadOrg(ctx context.Context, orgID string) (*Org, error) {
	var o Org
	err := s.db.QueryRowContext(ctx, `
		SELECT id, name, status, created_at FROM organizations
		WHERE id = $1 AND deleted_at IS NULL`, orgID).
		Scan(&o.ID, &o.Name, &o.Status, &o.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NotFound()
	}
	if err != nil {
		return nil, fmt.Errorf("org: load org: %w", err)
	}
	return &o, nil
}

// RenameOrg renames the session's current organization and audits org.renamed
// with before/after {name, status} in the same transaction.
func (s *Service) RenameOrg(ctx context.Context, sess *auth.Session, in RenameOrgInput) (*Org, error) {
	if _, _, err := s.requirePermission(ctx, sess, rbac.OrgManage); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, apperror.ValidationFailed("name", "name is required")
	}
	scope, err := scopeFor(sess)
	if err != nil {
		return nil, err
	}
	now := s.clk.Now()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("org: rename begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var beforeName, beforeStatus string
	var createdAt time.Time
	err = tx.QueryRowContext(ctx, `SELECT name, status, created_at FROM organizations WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`, sess.CurrentOrgID).
		Scan(&beforeName, &beforeStatus, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NotFound()
	}
	if err != nil {
		return nil, fmt.Errorf("org: rename lock: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE organizations SET name = $1, updated_at = $2 WHERE id = $3`, name, now, sess.CurrentOrgID); err != nil {
		return nil, fmt.Errorf("org: rename update: %w", err)
	}
	if err := s.audit.WriteTenantTx(ctx, tx, scope, audit.Event{
		Actor: sess.UserID, Action: "org.renamed", TargetType: "organization", TargetID: sess.CurrentOrgID,
		Before: map[string]any{"name": beforeName, "status": beforeStatus},
		After:  map[string]any{"name": name, "status": beforeStatus},
		IP:     in.IP, UserAgent: in.UserAgent,
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("org: rename commit: %w", err)
	}
	return &Org{ID: sess.CurrentOrgID, Name: name, Status: beforeStatus, CreatedAt: createdAt}, nil
}
