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
	"github.com/poorCode/sass-platform/backend/internal/pagination"
	"github.com/poorCode/sass-platform/backend/internal/sqllike"
	"github.com/poorCode/sass-platform/backend/internal/tenant"
	"github.com/poorCode/sass-platform/backend/internal/token"
	"github.com/zeromicro/go-zero/core/logx"
)

// Org is the ops view of an Organization (ops-console §4.2).
type Org struct {
	ID           string
	Name         string
	Status       string
	CreatedAt    time.Time
	MemberCount  int64
	ProjectCount int64
}

// OrgPage is a cursor page of orgs.
type OrgPage struct {
	Items      []Org
	NextCursor *string
}

// OrgProject is a project summary under GET /orgs/:id/projects.
type OrgProject struct {
	ID        string
	Name      string
	Status    string
	CreatedAt time.Time
}

// OrgProjectPage is a cursor page of org projects.
type OrgProjectPage struct {
	Items      []OrgProject
	NextCursor *string
}

// ListOrgsInput filters GET /ops/api/orgs.
type ListOrgsInput struct {
	Status string
	Q      string
	Limit  int
	Cursor string
}

// CreateOrgInput is POST /ops/api/orgs.
type CreateOrgInput struct {
	Name       string
	OwnerEmail string
}

// CreateOrgOutput is the one-time provisioning response: the invite link and
// plaintext token are shown once and never stored.
type CreateOrgOutput struct {
	Org        Org
	InviteLink string
	Token      string
}

// ListOrgProjectsInput is GET /ops/api/orgs/:id/projects.
type ListOrgProjectsInput struct {
	OrgID  string
	Limit  int
	Cursor string
}

// ListOrgs lists Organizations with optional status filter, q match on name or
// id, cursor pagination ordered created_at DESC, id DESC and member/project
// counts (ops-console §4.2).
func (s *Service) ListOrgs(ctx context.Context, in ListOrgsInput) (*OrgPage, error) {
	limit, err := pageLimit(in.Limit)
	if err != nil {
		return nil, err
	}
	switch in.Status {
	case "", "active", "suspended", "deleted":
	default:
		return nil, apperror.ValidationFailed("status", "status must be one of active, suspended, deleted")
	}

	where := []string{"o.deleted_at IS NULL"}
	args := []any{}
	n := 1
	if in.Status != "" {
		where = append(where, fmt.Sprintf("o.status = $%d", n))
		args = append(args, in.Status)
		n++
	}
	if q := strings.TrimSpace(in.Q); q != "" {
		where = append(where, fmt.Sprintf("(o.name ILIKE $%d OR o.id = $%d)", n+1, n))
		args = append(args, q, sqllike.Contains(q))
		n += 2
	}
	cursorTS, cursorID, hasCursor, err := decodeIDCursor(in.Cursor)
	if err != nil {
		return nil, err
	}
	if hasCursor {
		where = append(where, fmt.Sprintf("(o.created_at, o.id) < ($%d, $%d)", n, n+1))
		args = append(args, cursorTS, cursorID)
		n += 2
	}
	query := fmt.Sprintf(`
		SELECT o.id, o.name, o.status, o.created_at,
		       (SELECT count(*) FROM memberships m WHERE m.org_id = o.id AND m.status = 'active' AND m.deleted_at IS NULL),
		       (SELECT count(*) FROM projects p WHERE p.org_id = o.id AND p.deleted_at IS NULL)
		FROM organizations o
		WHERE %s
		ORDER BY o.created_at DESC, o.id DESC LIMIT $%d`, strings.Join(where, " AND "), n)
	args = append(args, limit+1)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("ops list orgs: %w", err)
	}
	defer rows.Close()
	var orgs []Org
	for rows.Next() {
		var o Org
		if err := rows.Scan(&o.ID, &o.Name, &o.Status, &o.CreatedAt, &o.MemberCount, &o.ProjectCount); err != nil {
			return nil, fmt.Errorf("ops list orgs: scan: %w", err)
		}
		orgs = append(orgs, o)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	page, next := pagination.PageFrom(orgs, limit, func(o Org) string { return cursorKey(o.CreatedAt, o.ID) })
	return &OrgPage{Items: page.Items, NextCursor: next}, nil
}

const orgSelect = `
	SELECT o.id, o.name, o.status, o.created_at,
	       (SELECT count(*) FROM memberships m WHERE m.org_id = o.id AND m.status = 'active' AND m.deleted_at IS NULL),
	       (SELECT count(*) FROM projects p WHERE p.org_id = o.id AND p.deleted_at IS NULL)
	FROM organizations o WHERE o.id = $1 AND o.deleted_at IS NULL`

func scanOrg(scan func(...any) error) (*Org, error) {
	var o Org
	if err := scan(&o.ID, &o.Name, &o.Status, &o.CreatedAt, &o.MemberCount, &o.ProjectCount); err != nil {
		return nil, err
	}
	return &o, nil
}

// GetOrg returns one Organization with member/project counts.
func (s *Service) GetOrg(ctx context.Context, id string) (*Org, error) {
	rows, err := s.db.QueryContext(ctx, orgSelect, id)
	if err != nil {
		return nil, fmt.Errorf("ops get org: %w", err)
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, apperror.NotFound()
	}
	o, err := scanOrg(rows.Scan)
	if err != nil {
		return nil, fmt.Errorf("ops get org: scan: %w", err)
	}
	return o, rows.Err()
}

// CreateOrg provisions an Organization and its first Owner invitation in one
// transaction (ops-console §4.2, T-OPS-06): organizations row + one invitations
// row (role=owner, invited_by=system, 7-day expiry, one-time token stored as
// SHA-256 only). org.created and invitation.created are dual-written to
// ops_audit_events and the new org's audit_events with actor
// ops_admin:<opu_id>. The plaintext token is returned once.
func (s *Service) CreateOrg(ctx context.Context, actor Actor, in CreateOrgInput) (*CreateOrgOutput, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, apperror.ValidationFailed("name", "name is required")
	}
	ownerEmail := normalizeEmail(in.OwnerEmail)
	if ownerEmail == "" || !strings.Contains(ownerEmail, "@") {
		return nil, apperror.ValidationFailed("owner_email", "owner_email must be a valid email address")
	}

	tokenPlain, tokenHash := token.GenerateInviteToken()
	now := s.clk.Now()
	orgID := ids.Real("org_")
	invID := ids.Real("inv_")
	expiresAt := now.Add(s.cfg.InviteTTL)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("ops create org: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `INSERT INTO organizations (id, name, status, created_at, updated_at)
		VALUES ($1, $2, 'active', $3, $3)`, orgID, name, now); err != nil {
		return nil, fmt.Errorf("ops create org: insert org: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO invitations
		(inv_id, org_id, email, role, token_hash, invited_by, status, expires_at, created_at, updated_at)
		VALUES ($1, $2, $3, 'owner', $4, 'system', 'pending', $5, $6, $6)`,
		invID, orgID, ownerEmail, tokenHash, expiresAt, now); err != nil {
		return nil, fmt.Errorf("ops create org: insert invitation: %w", err)
	}

	scope, err := tenant.NewScope(orgID)
	if err != nil {
		return nil, err
	}
	// Dual-write: ops_audit_events (actor=opu_...) + tenant audit_events
	// (actor=ops_admin:<opu_id>) in the same transaction.
	if err := s.audit.WriteTenantAndOpsTx(ctx, tx, scope, audit.Event{
		Actor: actor.dualActor(), Action: "org.created", TargetType: "org", TargetID: orgID,
		After: map[string]any{"name": name, "status": "active"},
		IP:    actor.IP, UserAgent: actor.UserAgent, CreatedAt: now,
	}); err != nil {
		return nil, err
	}
	if err := s.audit.WriteTenantAndOpsTx(ctx, tx, scope, audit.Event{
		Actor: actor.dualActor(), Action: "invitation.created", TargetType: "invitation", TargetID: invID,
		After: map[string]any{"email": ownerEmail, "role": "owner", "status": "pending", "expires_at": formatTime(expiresAt)},
		IP:    actor.IP, UserAgent: actor.UserAgent, CreatedAt: now,
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("ops create org: commit: %w", err)
	}

	org, err := s.GetOrg(ctx, orgID)
	if err != nil {
		return nil, err
	}
	return &CreateOrgOutput{
		Org:        *org,
		InviteLink: s.link("/invite/", tokenPlain),
		Token:      tokenPlain,
	}, nil
}

// link builds a console URL (invite/reset) from ConsoleBaseURL + path + token.
func (s *Service) link(prefix, tokenPlain string) string {
	base := strings.TrimRight(s.cfg.ConsoleBaseURL, "/")
	return base + prefix + tokenPlain
}

// SuspendOrg transitions an Organization active → suspended and dual-writes
// org.suspended (ops-console §4.2). Suspending blocks console login and all
// API calls (enforced by the tenant console/data plane reading org status);
// existing tenant sessions keep only logout + GET /session. Illegal transitions
// are 409 invalid_state_transition.
func (s *Service) SuspendOrg(ctx context.Context, actor Actor, id string) (*Org, error) {
	return s.transitionOrg(ctx, actor, id, "suspended", "org.suspended")
}

// ResumeOrg transitions an Organization suspended → active and dual-writes
// org.resumed.
func (s *Service) ResumeOrg(ctx context.Context, actor Actor, id string) (*Org, error) {
	return s.transitionOrg(ctx, actor, id, "active", "org.resumed")
}

func (s *Service) transitionOrg(ctx context.Context, actor Actor, id, target, action string) (*Org, error) {
	now := s.clk.Now()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("ops %s: begin: %w", action, err)
	}
	defer func() { _ = tx.Rollback() }()

	var name, status string
	var deletedAt sql.NullTime
	err = tx.QueryRowContext(ctx, `SELECT name, status, deleted_at FROM organizations WHERE id = $1 FOR UPDATE`, id).
		Scan(&name, &status, &deletedAt)
	if errors.Is(err, sql.ErrNoRows) || deletedAt.Valid {
		return nil, apperror.NotFound()
	}
	if err != nil {
		return nil, fmt.Errorf("ops %s: load org: %w", action, err)
	}
	allowed := (status == "active" && target == "suspended") || (status == "suspended" && target == "active")
	if !allowed {
		return nil, apperror.New("invalid_state_transition", "")
	}
	if _, err := tx.ExecContext(ctx, `UPDATE organizations SET status = $1, updated_at = $2 WHERE id = $3`, target, now, id); err != nil {
		return nil, fmt.Errorf("ops %s: update org: %w", action, err)
	}
	scope, serr := tenant.NewScope(id)
	if serr != nil {
		return nil, serr
	}
	if err := s.audit.WriteTenantAndOpsTx(ctx, tx, scope, audit.Event{
		Actor: actor.dualActor(), Action: action, TargetType: "org", TargetID: id,
		Before: map[string]any{"name": name, "status": status},
		After:  map[string]any{"name": name, "status": target},
		IP:     actor.IP, UserAgent: actor.UserAgent, CreatedAt: now,
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("ops %s: commit: %w", action, err)
	}
	// Org status is part of the gateway's cached auth decision (organization_
	// suspended 403), so suspend/resume must flush every API key auth-cache
	// entry of the org (ADR-0003). Runs after commit; a Redis failure is
	// logged and the 60s positive TTL bounds staleness.
	s.invalidateOrgKeyAuthCache(ctx, id)
	return s.GetOrg(ctx, id)
}

// invalidateOrgKeyAuthCache deletes the gateway auth-cache entries for every
// API key of the org's projects and every Personal API Key of the org
// (including revoked/soft-deleted rows, so a stale positive or negative entry
// can never survive). A nil Redis client is a no-op.
func (s *Service) invalidateOrgKeyAuthCache(ctx context.Context, orgID string) {
	if s.rds == nil {
		return
	}
	scope, serr := tenant.NewScope(orgID)
	if serr != nil {
		logx.WithContext(ctx).Errorf("ops: invalid org cache scope: %v", serr)
		return
	}
	rows, err := tenant.NewScoped(s.db, scope).Query(ctx, `SELECT key_hash FROM api_keys WHERE org_id = $1`)
	if err != nil {
		logx.WithContext(ctx).Errorf("ops: list key hashes for cache invalidation: %v", err)
		return
	}
	defer rows.Close()
	var hashes []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			logx.WithContext(ctx).Errorf("ops: scan key hash: %v", err)
			return
		}
		hashes = append(hashes, h)
	}
	if err := rows.Err(); err != nil {
		logx.WithContext(ctx).Errorf("ops: key hash rows: %v", err)
		return
	}
	if err := apikey.InvalidateAuthCache(ctx, s.rds, hashes...); err != nil {
		logx.WithContext(ctx).Errorf("ops: invalidate auth cache: %v", err)
	}
	apikey.InvalidatePersonalKeyAuthCache(ctx, s.db, s.rds, orgID, "")
}

// ListOrgProjects lists one Organization's projects (non-deleted) with cursor
// pagination ordered created_at DESC, id DESC. Missing/deleted org → 404.
func (s *Service) ListOrgProjects(ctx context.Context, in ListOrgProjectsInput) (*OrgProjectPage, error) {
	limit, err := pageLimit(in.Limit)
	if err != nil {
		return nil, err
	}
	var exists bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM organizations WHERE id = $1 AND deleted_at IS NULL)`, in.OrgID).Scan(&exists); err != nil {
		return nil, fmt.Errorf("ops list org projects: check org: %w", err)
	}
	if !exists {
		return nil, apperror.NotFound()
	}
	where := []string{"org_id = $1", "deleted_at IS NULL"}
	args := []any{in.OrgID}
	n := 2
	cursorTS, cursorID, hasCursor, err := decodeIDCursor(in.Cursor)
	if err != nil {
		return nil, err
	}
	if hasCursor {
		where = append(where, fmt.Sprintf("(created_at, id) < ($%d, $%d)", n, n+1))
		args = append(args, cursorTS, cursorID)
		n += 2
	}
	query := fmt.Sprintf(`SELECT id, name, status, created_at FROM projects WHERE %s
		ORDER BY created_at DESC, id DESC LIMIT $%d`, strings.Join(where, " AND "), n)
	args = append(args, limit+1)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("ops list org projects: %w", err)
	}
	defer rows.Close()
	var items []OrgProject
	for rows.Next() {
		var p OrgProject
		if err := rows.Scan(&p.ID, &p.Name, &p.Status, &p.CreatedAt); err != nil {
			return nil, fmt.Errorf("ops list org projects: scan: %w", err)
		}
		items = append(items, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	page, next := pagination.PageFrom(items, limit, func(p OrgProject) string { return cursorKey(p.CreatedAt, p.ID) })
	return &OrgProjectPage{Items: page.Items, NextCursor: next}, nil
}

func normalizeEmail(e string) string {
	return strings.ToLower(strings.TrimSpace(e))
}
