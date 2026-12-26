// Package projects implements the console project lifecycle
// (docs/api/console-api.md §2.3, §3, §4, §5, §7, §9; ADR-0001, ADR-0003;
// GLOSSARY.md Project).
//
// Projects belong to the session's current Organization; every query is
// tenant-scoped (ADR-0001) and cross-Org ids are 404 not_found. Project names
// are unique among non-deleted projects of the Org (409 conflict). Statuses
// move active ↔ archived, and deleted is terminal (soft delete). Archived
// projects are read-only: every write on an archived project is
// 409 project_archived (T-ISO-05 control-plane semantics), except unarchive.
//
// Archive/unarchive/delete invalidate the gateway auth cache entries of the
// project's API keys in the same request (ADR-0003, T-AUTH-03) so keys stop
// authenticating immediately (archived projects' keys fail auth; deleted
// projects' keys are revoked and soft-deleted).
//
// Every mutation writes its tenant audit event in the same transaction as the
// business change with before/after whitelisted to {name, status}.
package projects

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/poorCode/sass-platform/backend/console-api/internal/access"
	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/internal/apikey"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/audit"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/pagination"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
	"github.com/poorCode/sass-platform/backend/internal/tenant"
	"github.com/zeromicro/go-zero/core/logx"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// Project statuses (projects.status CHECK constraint).
const (
	StatusActive   = "active"
	StatusArchived = "archived"
	StatusDeleted  = "deleted"
)

// Project is the project view (GET /projects, GET /projects/:id, ...).
type Project struct {
	ID         string
	Name       string
	Status     string
	CreatedAt  time.Time
	UpdatedAt  time.Time
	ArchivedAt *time.Time
}

// CreateInput is the input of CreateProject.
type CreateInput struct {
	Name      string
	IP        string
	UserAgent string
}

// ListInput is the input of ListProjects.
type ListInput struct {
	Limit  int
	Cursor string
}

// ProjectPage is one cursor-paginated page of projects.
type ProjectPage struct {
	Items      []Project
	NextCursor *string
}

// PatchInput is the input of PatchProject.
type PatchInput struct {
	ID        string
	Name      string
	IP        string
	UserAgent string
}

// ArchiveInput is the input of ArchiveProject and UnarchiveProject.
type ArchiveInput struct {
	ID        string
	IP        string
	UserAgent string
}

// DeleteInput is the input of DeleteProject (requires the caller's password).
type DeleteInput struct {
	ID        string
	Password  string
	IP        string
	UserAgent string
}

// Service implements the project use cases.
type Service struct {
	db    *sql.DB
	rds   *redis.Redis
	clk   clock.Clock
	audit *audit.Writer
}

// NewService creates the projects Service. rds may be nil (auth-cache
// invalidation becomes a no-op).
func NewService(db *sql.DB, rds *redis.Redis, clk clock.Clock) *Service {
	if clk == nil {
		clk = clock.System{}
	}
	return &Service{db: db, rds: rds, clk: clk, audit: audit.NewWriterWithNow(db, clk.Now)}
}

const projectColumns = `id, name, status, created_at, updated_at, archived_at`

func scanProject(sc interface{ Scan(...any) error }) (Project, error) {
	var p Project
	var archivedAt sql.NullTime
	if err := sc.Scan(&p.ID, &p.Name, &p.Status, &p.CreatedAt, &p.UpdatedAt, &archivedAt); err != nil {
		return Project{}, err
	}
	if archivedAt.Valid {
		t := archivedAt.Time
		p.ArchivedAt = &t
	}
	return p, nil
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// CreateProject creates a project in the session's current org
// (POST /projects): Owner/Admin only; name trimmed and required; unique among
// non-deleted projects of the org (409 conflict); audits project.created.
func (s *Service) CreateProject(ctx context.Context, sess *auth.Session, in CreateInput) (*Project, error) {
	if _, _, err := access.RequirePermission(ctx, s.db, sess, rbac.ProjectManage); err != nil {
		return nil, err
	}
	name, err := access.CleanName(in.Name)
	if err != nil {
		return nil, err
	}
	scope, err := access.ScopeFor(sess)
	if err != nil {
		return nil, err
	}
	now := s.clk.Now()
	id := ids.Real("prj_")

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("projects: create begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	scoped := tenant.NewScoped(tx, scope)
	if _, err := scoped.Exec(ctx, `
		INSERT INTO projects (org_id, id, name, status, created_at, updated_at)
		VALUES ($1, $2, $3, 'active', $4, $4)`,
		id, name, now); err != nil {
		if isUniqueViolation(err) {
			return nil, apperror.Conflict("")
		}
		return nil, fmt.Errorf("projects: create insert: %w", err)
	}
	if err := s.audit.WriteTenantTx(ctx, tx, scope, audit.Event{
		Actor: sess.UserID, Action: "project.created", TargetType: "project", TargetID: id,
		After:     map[string]any{"name": name, "status": StatusActive},
		IP:        in.IP,
		UserAgent: in.UserAgent,
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("projects: create commit: %w", err)
	}
	return &Project{ID: id, Name: name, Status: StatusActive, CreatedAt: now, UpdatedAt: now}, nil
}

// ListProjects lists non-deleted projects of the session's current org
// (GET /projects), newest first (created_at DESC, id DESC), cursor-paginated.
// All roles may read. Archived projects are included with their status and
// archived_at.
func (s *Service) ListProjects(ctx context.Context, sess *auth.Session, in ListInput) (*ProjectPage, error) {
	if _, _, err := access.RequirePermission(ctx, s.db, sess, rbac.Read); err != nil {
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
	scope, err := access.ScopeFor(sess)
	if err != nil {
		return nil, err
	}
	rows, err := tenant.NewScoped(s.db, scope).Query(ctx, `
		SELECT `+projectColumns+`
		FROM projects
		WHERE org_id = $1 AND deleted_at IS NULL
		  AND ($2::timestamptz IS NULL OR (created_at, id) < ($2, $3))
		ORDER BY created_at DESC, id DESC
		LIMIT $4`,
		nullableTime(cursorCreated), cursorID, limit+1)
	if err != nil {
		return nil, fmt.Errorf("projects: list: %w", err)
	}
	defer rows.Close()
	items := make([]Project, 0, limit)
	for rows.Next() {
		p, serr := scanProject(rows)
		if serr != nil {
			return nil, fmt.Errorf("projects: scan: %w", serr)
		}
		items = append(items, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("projects: list rows: %w", err)
	}
	var next *string
	if len(items) > limit {
		items = items[:limit]
		c := pagination.EncodeCursor(encodeTimeIDCursor(items[len(items)-1].CreatedAt, items[len(items)-1].ID))
		next = &c
	}
	return &ProjectPage{Items: items, NextCursor: next}, nil
}

// GetProject returns one non-deleted project of the session's current org
// (GET /projects/:id); cross-org or missing ids are 404 not_found.
func (s *Service) GetProject(ctx context.Context, sess *auth.Session, id string) (*Project, error) {
	if _, _, err := access.RequirePermission(ctx, s.db, sess, rbac.Read); err != nil {
		return nil, err
	}
	scope, err := access.ScopeFor(sess)
	if err != nil {
		return nil, err
	}
	p, err := loadProject(ctx, s.db, scope, id, false)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, apperror.NotFound()
	}
	return p, nil
}

// PatchProject renames a project (PATCH /projects/:id): Owner/Admin only;
// archived projects are 409 project_archived; duplicate names among
// non-deleted projects of the org are 409 conflict; a no-op rename returns
// the project unchanged without writing audit.
func (s *Service) PatchProject(ctx context.Context, sess *auth.Session, in PatchInput) (*Project, error) {
	if _, _, err := access.RequirePermission(ctx, s.db, sess, rbac.ProjectManage); err != nil {
		return nil, err
	}
	name, err := access.CleanName(in.Name)
	if err != nil {
		return nil, err
	}
	scope, err := access.ScopeFor(sess)
	if err != nil {
		return nil, err
	}
	now := s.clk.Now()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("projects: patch begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	p, err := loadProject(ctx, tx, scope, in.ID, true)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, apperror.NotFound()
	}
	if p.Status == StatusArchived {
		return nil, apperror.New("project_archived", "")
	}
	if p.Status == StatusDeleted {
		return nil, apperror.NotFound()
	}
	if p.Name == name {
		return p, nil
	}
	if _, err := tenant.NewScoped(tx, scope).Exec(ctx, `
		UPDATE projects SET name = $2, updated_at = $3
		WHERE org_id = $1 AND id = $4`, name, now, in.ID); err != nil {
		if isUniqueViolation(err) {
			return nil, apperror.Conflict("")
		}
		return nil, fmt.Errorf("projects: patch update: %w", err)
	}
	if err := s.audit.WriteTenantTx(ctx, tx, scope, audit.Event{
		Actor: sess.UserID, Action: "project.renamed", TargetType: "project", TargetID: in.ID,
		Before: map[string]any{"name": p.Name, "status": p.Status},
		After:  map[string]any{"name": name, "status": p.Status},
		IP:     in.IP, UserAgent: in.UserAgent,
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("projects: patch commit: %w", err)
	}
	p.Name = name
	p.UpdatedAt = now
	return p, nil
}

// ArchiveProject archives a project (POST /projects/:id/archive): Owner/Admin
// only; archived projects are 409 project_archived; audits project.archived and
// invalidates the gateway auth cache of the project's API keys (their auth
// fails immediately; ADR-0003).
func (s *Service) ArchiveProject(ctx context.Context, sess *auth.Session, in ArchiveInput) (*Project, error) {
	return s.setArchive(ctx, sess, in, true)
}

// UnarchiveProject restores an archived project to active
// (POST /projects/:id/unarchive): Owner/Admin only; an already-active project
// is returned unchanged without audit; audited as project.unarchived; the
// project's key auth-cache entries are invalidated so negative cache entries
// are dropped too.
func (s *Service) UnarchiveProject(ctx context.Context, sess *auth.Session, in ArchiveInput) (*Project, error) {
	return s.setArchive(ctx, sess, in, false)
}

func (s *Service) setArchive(ctx context.Context, sess *auth.Session, in ArchiveInput, archive bool) (*Project, error) {
	if _, _, err := access.RequirePermission(ctx, s.db, sess, rbac.ProjectManage); err != nil {
		return nil, err
	}
	scope, err := access.ScopeFor(sess)
	if err != nil {
		return nil, err
	}
	now := s.clk.Now()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("projects: archive begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	p, err := loadProject(ctx, tx, scope, in.ID, true)
	if err != nil {
		return nil, err
	}
	if p == nil || p.Status == StatusDeleted {
		return nil, apperror.NotFound()
	}
	if archive {
		if p.Status == StatusArchived {
			return nil, apperror.New("project_archived", "")
		}
		if _, err := tenant.NewScoped(tx, scope).Exec(ctx, `
			UPDATE projects SET status = 'archived', archived_at = $2, updated_at = $2
			WHERE org_id = $1 AND id = $3`, now, in.ID); err != nil {
			return nil, fmt.Errorf("projects: archive update: %w", err)
		}
		if err := s.audit.WriteTenantTx(ctx, tx, scope, audit.Event{
			Actor: sess.UserID, Action: "project.archived", TargetType: "project", TargetID: in.ID,
			Before: map[string]any{"name": p.Name, "status": StatusActive},
			After:  map[string]any{"name": p.Name, "status": StatusArchived},
			IP:     in.IP, UserAgent: in.UserAgent,
		}); err != nil {
			return nil, err
		}
		if err := tx.Commit(); err != nil {
			return nil, fmt.Errorf("projects: archive commit: %w", err)
		}
		s.invalidateProjectKeyAuthCache(ctx, scope, in.ID)
		p.Status = StatusArchived
		p.ArchivedAt = &now
		p.UpdatedAt = now
		return p, nil
	}
	if p.Status != StatusArchived {
		// Already active: no-op, no audit.
		return p, nil
	}
	if _, err := tenant.NewScoped(tx, scope).Exec(ctx, `
		UPDATE projects SET status = 'active', archived_at = NULL, updated_at = $2
		WHERE org_id = $1 AND id = $3`, now, in.ID); err != nil {
		return nil, fmt.Errorf("projects: unarchive update: %w", err)
	}
	if err := s.audit.WriteTenantTx(ctx, tx, scope, audit.Event{
		Actor: sess.UserID, Action: "project.unarchived", TargetType: "project", TargetID: in.ID,
		Before: map[string]any{"name": p.Name, "status": StatusArchived},
		After:  map[string]any{"name": p.Name, "status": StatusActive},
		IP:     in.IP, UserAgent: in.UserAgent,
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("projects: unarchive commit: %w", err)
	}
	s.invalidateProjectKeyAuthCache(ctx, scope, in.ID)
	p.Status = StatusActive
	p.ArchivedAt = nil
	p.UpdatedAt = now
	return p, nil
}

// DeleteProject soft-deletes a project (DELETE /projects/:id): Owner/Admin
// only; requires the caller's current password (400 validation_failed when
// absent, 401 invalid_credentials when wrong); cross-org/missing ids are 404
// not_found; archived projects are read-only (409 project_archived) until
// restored; the project and all its API keys are soft-deleted in one
// transaction, active/disabled keys become revoked (audited api_key.revoked),
// and the gateway auth cache entries for all the project's keys are deleted
// so they fail authentication immediately (ADR-0003). Audited as
// project.deleted.
func (s *Service) DeleteProject(ctx context.Context, sess *auth.Session, in DeleteInput) error {
	if _, _, err := access.RequirePermission(ctx, s.db, sess, rbac.ProjectManage); err != nil {
		return err
	}
	scope, err := access.ScopeFor(sess)
	if err != nil {
		return err
	}
	now := s.clk.Now()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("projects: delete begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	p, err := loadProject(ctx, tx, scope, in.ID, true)
	if err != nil {
		return err
	}
	if p == nil || p.Status == StatusDeleted {
		return apperror.NotFound()
	}
	if p.Status == StatusArchived {
		return apperror.New("project_archived", "")
	}
	if err := access.VerifyPassword(ctx, s.db, sess.UserID, in.Password); err != nil {
		return err
	}

	scoped := tenant.NewScoped(tx, scope)
	// Revoke the non-revoked keys first and audit each transition.
	rows, err := scoped.Query(ctx, `
		SELECT key_id, name, last4, expires_at
		FROM api_keys
		WHERE org_id = $1 AND project_id = $2 AND status IN ('active', 'disabled') AND deleted_at IS NULL
		ORDER BY key_id
		FOR UPDATE`, in.ID)
	if err != nil {
		return fmt.Errorf("projects: delete list active keys: %w", err)
	}
	type revokedKey struct {
		id, name, last4 string
		expiresAt       sql.NullTime
	}
	var toRevoke []revokedKey
	for rows.Next() {
		var k revokedKey
		if err := rows.Scan(&k.id, &k.name, &k.last4, &k.expiresAt); err != nil {
			rows.Close()
			return fmt.Errorf("projects: delete scan key: %w", err)
		}
		toRevoke = append(toRevoke, k)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("projects: delete key rows: %w", err)
	}
	rows.Close()
	for _, k := range toRevoke {
		if _, err := scoped.Exec(ctx, `
			UPDATE api_keys SET status = 'revoked', revoked_at = $2, updated_at = $2, deleted_at = $2
			WHERE org_id = $1 AND key_id = $3`, now, k.id); err != nil {
			return fmt.Errorf("projects: delete revoke key: %w", err)
		}
		before := map[string]any{"name": k.name, "status": StatusActive, "last4": k.last4}
		if k.expiresAt.Valid {
			before["expires_at"] = k.expiresAt.Time.UTC().Format(time.RFC3339)
		}
		after := map[string]any{"name": k.name, "status": "revoked", "last4": k.last4}
		if k.expiresAt.Valid {
			after["expires_at"] = k.expiresAt.Time.UTC().Format(time.RFC3339)
		}
		if err := s.audit.WriteTenantTx(ctx, tx, scope, audit.Event{
			Actor: sess.UserID, Action: "api_key.revoked", TargetType: "api_key", TargetID: k.id,
			Before: before, After: after,
			IP: in.IP, UserAgent: in.UserAgent,
		}); err != nil {
			return err
		}
	}
	// Soft-delete the already-revoked keys too so they disappear with the
	// project while their audit history is retained.
	if _, err := scoped.Exec(ctx, `
		UPDATE api_keys SET deleted_at = $2, updated_at = $2
		WHERE org_id = $1 AND project_id = $3 AND deleted_at IS NULL`, now, in.ID); err != nil {
		return fmt.Errorf("projects: delete soft-delete keys: %w", err)
	}
	if _, err := scoped.Exec(ctx, `
		UPDATE projects SET status = 'deleted', deleted_at = $2, updated_at = $2
		WHERE org_id = $1 AND id = $3`, now, in.ID); err != nil {
		return fmt.Errorf("projects: delete update: %w", err)
	}
	if err := s.audit.WriteTenantTx(ctx, tx, scope, audit.Event{
		Actor: sess.UserID, Action: "project.deleted", TargetType: "project", TargetID: in.ID,
		Before: map[string]any{"name": p.Name, "status": p.Status},
		After:  map[string]any{"name": p.Name, "status": StatusDeleted},
		IP:     in.IP, UserAgent: in.UserAgent,
	}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("projects: delete commit: %w", err)
	}
	s.invalidateProjectKeyAuthCache(ctx, scope, in.ID)
	return nil
}

// loadProject loads one non-deleted project within scope, optionally locking
// the row FOR UPDATE in tx. A missing/cross-org row returns (nil, nil).
func loadProject(ctx context.Context, q tenant.Execer, scope tenant.Scope, id string, forUpdate bool) (*Project, error) {
	query := `SELECT ` + projectColumns + ` FROM projects WHERE org_id = $1 AND id = $2 AND deleted_at IS NULL`
	if forUpdate {
		query += ` FOR UPDATE`
	}
	p, err := scanProject(tenant.NewScoped(q, scope).QueryRow(ctx, query, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("projects: load: %w", err)
	}
	return &p, nil
}

// invalidateProjectKeyAuthCache deletes the gateway auth-cache entries of all
// API keys of projectID (including soft-deleted rows, so a stale positive or
// negative entry can never survive). Errors are logged: the business change is
// already committed and the cache TTL bounds staleness (ADR-0003).
func (s *Service) invalidateProjectKeyAuthCache(ctx context.Context, scope tenant.Scope, projectID string) {
	if s.rds == nil {
		return
	}
	rows, err := tenant.NewScoped(s.db, scope).Query(ctx, `
		SELECT key_hash FROM api_keys WHERE org_id = $1 AND project_id = $2`, projectID)
	if err != nil {
		logx.WithContext(ctx).Errorf("projects: list key hashes for cache invalidation: %v", err)
		return
	}
	defer rows.Close()
	var hashes []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			logx.WithContext(ctx).Errorf("projects: scan key hash: %v", err)
			return
		}
		hashes = append(hashes, h)
	}
	if err := rows.Err(); err != nil {
		logx.WithContext(ctx).Errorf("projects: key hash rows: %v", err)
		return
	}
	if err := apikey.InvalidateAuthCache(ctx, s.rds, hashes...); err != nil {
		logx.WithContext(ctx).Errorf("projects: invalidate auth cache: %v", err)
	}
}

// parseLimit validates the request limit: 0 means the default; out-of-range
// values are 400 validation_failed with param "limit".
func parseLimit(limit int) (int, error) {
	if limit == 0 {
		return pagination.DefaultLimit, nil
	}
	if limit < 1 || limit > pagination.MaxLimit {
		return 0, apperror.ValidationFailed("limit", "limit must be between 1 and "+strconv.Itoa(pagination.MaxLimit))
	}
	return limit, nil
}

func nullableTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t
}

// encodeTimeIDCursor encodes a (time, id) pagination key.
func encodeTimeIDCursor(t time.Time, id string) string {
	return t.UTC().Format(time.RFC3339Nano) + "|" + id
}

// decodeTimeIDCursor decodes a cursor produced by encodeTimeIDCursor.
func decodeTimeIDCursor(raw string) (time.Time, string, error) {
	for i := 0; i < len(raw); i++ {
		if raw[i] == '|' {
			if i == 0 || i == len(raw)-1 {
				return time.Time{}, "", fmt.Errorf("invalid cursor")
			}
			ts, err := time.Parse(time.RFC3339Nano, raw[:i])
			if err != nil {
				return time.Time{}, "", err
			}
			return ts, raw[i+1:], nil
		}
	}
	return time.Time{}, "", fmt.Errorf("invalid cursor")
}
