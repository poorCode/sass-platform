// Package personalkeys implements the Personal API Key lifecycle
// (docs/api/console-api.md §2.9, §3, §6, §9; GLOSSARY.md Personal API Key /
// Key Rotation; ADR-0023; docs/architecture/data-plane-gateway.md §2;
// docs/architecture/console-identity.md §6).
//
// A Personal API Key belongs to the session's Membership: every active role
// (including Viewer) may read, create and rotate their own key, and an
// endpoint only ever operates on the caller's own (org_id, user_id) — there is
// no member id in the URL and no way to address another user's key.
//
// At most one non-revoked key exists per membership. Creating binds the key to
// the Organization's earliest active Project by (created_at, id); rotate
// atomically revokes the old key and inserts a replacement rebound to the
// current earliest active Project (no grace period). Only the SHA-256 hash and
// last4 are stored; the plaintext `sk-` + 43 base62 is returned exactly once
// on create and rotate. The state machine is active -> revoked (terminal).
// A Membership removal or User disable does not change the stored key status:
// the gateway auth decision fails while inactive and recovers once re-added or
// re-enabled (ADR-0023).
//
// Every write audits personal_api_key.create / personal_api_key.rotate with
// before/after whitelisted to last4/status/project_id (never plaintext/hash)
// in the same transaction, and after commit deletes the gateway auth-cache
// entry `apikey:auth:<sha256>` for the old key (and the new hash) so revocation
// takes effect immediately (ADR-0003).
package personalkeys

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/poorCode/sass-platform/backend/console-api/internal/access"
	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/internal/apikey"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/audit"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
	"github.com/poorCode/sass-platform/backend/internal/tenant"
	"github.com/zeromicro/go-zero/core/logx"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

const (
	// StatusActive and StatusRevoked are the personal_api_keys.status values.
	StatusActive  = "active"
	StatusRevoked = "revoked"
	// TargetTypePersonalKey is the audit target_type for personal key events.
	TargetTypePersonalKey = "personal_api_key"
	// ActionCreate and ActionRotate are the tenant audit actions.
	ActionCreate = "personal_api_key.create"
	ActionRotate = "personal_api_key.rotate"
	// MaskedPrefix is the fixed prefix of the masked key display:
	// `sk-••••••••<last4>`.
	MaskedPrefix = "sk-••••••••"
)

// Key is the Personal API Key metadata view (GET /personal/api-key and the
// create/rotate responses). It never contains the plaintext or the hash.
type Key struct {
	KeyID       string
	Last4       string
	Masked      string
	Status      string
	CreatedAt   time.Time
	LastUsedAt  *time.Time
	ExpiresAt   *time.Time
	ProjectID   string
	ProjectName string
}

// View is the GET /personal/api-key response: the caller's current
// non-revoked key metadata (nil when none) and whether the Organization has
// an active Project to bind a key to.
type View struct {
	Key              *Key
	HasActiveProject bool
}

// CreateOutput carries the key metadata and the one-time plaintext secret.
type CreateOutput struct {
	Key    Key
	Secret string
}

// Input is the input of Create and Rotate.
type Input struct {
	IP        string
	UserAgent string
}

// Service implements the Personal API Key use cases.
type Service struct {
	db    *sql.DB
	rds   *redis.Redis
	clk   clock.Clock
	audit *audit.Writer
}

// NewService creates the personalkeys Service. rds may be nil (auth-cache
// invalidation becomes a no-op).
func NewService(db *sql.DB, rds *redis.Redis, clk clock.Clock) *Service {
	if clk == nil {
		clk = clock.System{}
	}
	return &Service{db: db, rds: rds, clk: clk, audit: audit.NewWriterWithNow(db, clk.Now)}
}

// activeProject is the earliest active Project of an Organization.
type activeProject struct {
	ID   string
	Name string
}

// earliestActiveProject returns the Organization's earliest active Project by
// (created_at, id), or nil when none exists. It runs on the caller's query
// handle (tx or db) within the tenant scope.
func earliestActiveProject(ctx context.Context, q tenant.Execer, scope tenant.Scope) (*activeProject, error) {
	var p activeProject
	err := tenant.NewScoped(q, scope).QueryRow(ctx, `
		SELECT id, name FROM projects
		WHERE org_id = $1 AND status = 'active' AND deleted_at IS NULL
		ORDER BY created_at ASC, id ASC
		LIMIT 1`).Scan(&p.ID, &p.Name)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("personalkeys: load earliest active project: %w", err)
	}
	return &p, nil
}

// lockMembership serializes personal key writes for one membership by locking
// the active membership row (and verifies it is still active inside tx).
func lockMembership(ctx context.Context, tx *sql.Tx, scope tenant.Scope, userID string) error {
	var memID string
	err := tenant.NewScoped(tx, scope).QueryRow(ctx, `
		SELECT mem_id FROM memberships
		WHERE org_id = $1 AND user_id = $2 AND status = 'active' AND deleted_at IS NULL
		FOR UPDATE`, userID).Scan(&memID)
	if errors.Is(err, sql.ErrNoRows) {
		return apperror.Forbidden()
	}
	if err != nil {
		return fmt.Errorf("personalkeys: lock membership: %w", err)
	}
	return nil
}

// currentKeyRow is a non-revoked personal_api_keys row with its bound project.
type currentKeyRow struct {
	KeyID       string
	Last4       string
	Status      string
	Hash        string
	CreatedAt   time.Time
	LastUsedAt  sql.NullTime
	ExpiresAt   sql.NullTime
	ProjectID   string
	ProjectName string
}

func (k currentKeyRow) view() Key {
	v := Key{
		KeyID: k.KeyID, Last4: k.Last4, Masked: MaskedPrefix + k.Last4,
		Status: k.Status, CreatedAt: k.CreatedAt,
		ProjectID: k.ProjectID, ProjectName: k.ProjectName,
	}
	if k.LastUsedAt.Valid {
		t := k.LastUsedAt.Time
		v.LastUsedAt = &t
	}
	if k.ExpiresAt.Valid {
		t := k.ExpiresAt.Time
		v.ExpiresAt = &t
	}
	return v
}

// keyAuditFields returns the whitelisted before/after payload for a personal
// key: last4, status and project_id only (never the plaintext or hash).
func keyAuditFields(k *currentKeyRow, status, projectID string) map[string]any {
	return map[string]any{"last4": k.Last4, "status": status, "project_id": projectID}
}

// Get returns the caller's current non-revoked Personal API Key metadata
// (GET /personal/api-key; any active role, own key only) and whether the
// Organization has an active Project. It never returns the plaintext or hash.
func (s *Service) Get(ctx context.Context, sess *auth.Session) (*View, error) {
	if _, _, err := access.RequirePermission(ctx, s.db, sess, rbac.Read); err != nil {
		return nil, err
	}
	scope, err := access.ScopeFor(sess)
	if err != nil {
		return nil, err
	}
	scoped := tenant.NewScoped(s.db, scope)
	var k currentKeyRow
	err = scoped.QueryRow(ctx, `
		SELECT k.key_id, k.last4, k.status, k.created_at, k.last_used_at, k.expires_at, k.project_id, p.name
		FROM personal_api_keys k
		JOIN projects p ON p.id = k.project_id AND p.org_id = k.org_id
		WHERE k.org_id = $1 AND k.user_id = $2 AND k.status <> 'revoked'
		LIMIT 1`, sess.UserID).
		Scan(&k.KeyID, &k.Last4, &k.Status, &k.CreatedAt, &k.LastUsedAt, &k.ExpiresAt, &k.ProjectID, &k.ProjectName)
	found := true
	if errors.Is(err, sql.ErrNoRows) {
		found = false
	} else if err != nil {
		return nil, fmt.Errorf("personalkeys: get: %w", err)
	}
	var activeCount int
	if err := scoped.QueryRow(ctx, `
		SELECT count(*) FROM projects
		WHERE org_id = $1 AND status = 'active' AND deleted_at IS NULL`).Scan(&activeCount); err != nil {
		return nil, fmt.Errorf("personalkeys: count active projects: %w", err)
	}
	view := &View{HasActiveProject: activeCount > 0}
	if found {
		v := k.view()
		view.Key = &v
	}
	return view, nil
}

// Create creates the caller's Personal API Key (POST /personal/api-key; any
// active role). It binds the key to the Organization's earliest active Project
// by (created_at, id). Errors:
//   - organization has no active Project -> 409 conflict (message asks the
//     caller to create a project first);
//   - the caller already has a non-revoked key -> 409 conflict;
//   - stores only SHA-256 + last4, returns the plaintext once;
//   - audits personal_api_key.create in the same transaction.
func (s *Service) Create(ctx context.Context, sess *auth.Session, in Input) (*CreateOutput, error) {
	if _, _, err := access.RequirePermission(ctx, s.db, sess, rbac.SelfManage); err != nil {
		return nil, err
	}
	scope, err := access.ScopeFor(sess)
	if err != nil {
		return nil, err
	}
	now := s.clk.Now()
	plain, hash, last4 := apikey.Generate()
	keyID := ids.Real("pky_")

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("personalkeys: create begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := lockMembership(ctx, tx, scope, sess.UserID); err != nil {
		return nil, err
	}
	proj, err := earliestActiveProject(ctx, tx, scope)
	if err != nil {
		return nil, err
	}
	if proj == nil {
		return nil, apperror.Conflict("An active project is required before creating a personal API key. Create a project first.")
	}
	scoped := tenant.NewScoped(tx, scope)
	var existing int
	if err := scoped.QueryRow(ctx, `
		SELECT count(*) FROM personal_api_keys
		WHERE org_id = $1 AND user_id = $2 AND status <> 'revoked'`, sess.UserID).Scan(&existing); err != nil {
		return nil, fmt.Errorf("personalkeys: count existing: %w", err)
	}
	if existing > 0 {
		return nil, apperror.Conflict("You already have a non-revoked personal API key. Rotate it instead.")
	}
	// tenant.NewScoped prepends org_id as $1 for org-level scopes.
	if _, err := scoped.Exec(ctx, `
		INSERT INTO personal_api_keys
			(org_id, key_id, user_id, project_id, key_hash, last4, status, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, 'active', $7, $7)`,
		keyID, sess.UserID, proj.ID, hash, last4, now); err != nil {
		if isUniqueViolation(err) {
			return nil, apperror.Conflict("You already have a non-revoked personal API key. Rotate it instead.")
		}
		return nil, fmt.Errorf("personalkeys: create insert: %w", err)
	}
	row := &currentKeyRow{KeyID: keyID, Last4: last4, Status: StatusActive, Hash: hash,
		CreatedAt: now, ProjectID: proj.ID, ProjectName: proj.Name}
	if err := s.audit.WriteTenantTx(ctx, tx, scope, audit.Event{
		Actor: sess.UserID, Action: ActionCreate, TargetType: TargetTypePersonalKey, TargetID: keyID,
		After: keyAuditFields(row, StatusActive, proj.ID),
		IP:    in.IP, UserAgent: in.UserAgent,
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("personalkeys: create commit: %w", err)
	}
	// A fresh key hash cannot be negatively cached (the key is random), but
	// evict any stale entry defensively.
	s.invalidateAuthCache(ctx, hash)
	return &CreateOutput{Key: row.view(), Secret: plain}, nil
}

// Rotate atomically creates a replacement Personal API Key and revokes the
// caller's current key (POST /personal/api-key/rotate; any active role):
//   - the caller must have a non-revoked key (else 409 conflict);
//   - the Organization must have an active Project (else 409 conflict, old key
//     unchanged) — the new key binds to the current earliest active Project;
//   - the old key is revoked (terminal, revoked_at=now) in the same
//     transaction; the plaintext is returned once;
//   - audits personal_api_key.rotate (target = old key id, before = old key,
//     after = new key; whitelisted last4/status/project_id);
//   - after commit invalidates the old key's gateway auth-cache entry.
func (s *Service) Rotate(ctx context.Context, sess *auth.Session, in Input) (*CreateOutput, error) {
	if _, _, err := access.RequirePermission(ctx, s.db, sess, rbac.SelfManage); err != nil {
		return nil, err
	}
	scope, err := access.ScopeFor(sess)
	if err != nil {
		return nil, err
	}
	now := s.clk.Now()
	plain, hash, last4 := apikey.Generate()
	newID := ids.Real("pky_")

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("personalkeys: rotate begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := lockMembership(ctx, tx, scope, sess.UserID); err != nil {
		return nil, err
	}
	scoped := tenant.NewScoped(tx, scope)
	var old currentKeyRow
	err = scoped.QueryRow(ctx, `
		SELECT k.key_id, k.last4, k.status, k.key_hash, k.created_at, k.last_used_at, k.expires_at, k.project_id, p.name
		FROM personal_api_keys k
		JOIN projects p ON p.id = k.project_id AND p.org_id = k.org_id
		WHERE k.org_id = $1 AND k.user_id = $2 AND k.status <> 'revoked'
		LIMIT 1
		FOR UPDATE OF k`, sess.UserID).
		Scan(&old.KeyID, &old.Last4, &old.Status, &old.Hash, &old.CreatedAt, &old.LastUsedAt, &old.ExpiresAt, &old.ProjectID, &old.ProjectName)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.Conflict("You do not have a personal API key to rotate. Create one first.")
	}
	if err != nil {
		return nil, fmt.Errorf("personalkeys: rotate lock current: %w", err)
	}
	proj, err := earliestActiveProject(ctx, tx, scope)
	if err != nil {
		return nil, err
	}
	if proj == nil {
		return nil, apperror.Conflict("An active project is required before rotating a personal API key. Create a project first.")
	}
	oldBefore := keyAuditFields(&old, old.Status, old.ProjectID)
	if _, err := scoped.Exec(ctx, `
		UPDATE personal_api_keys SET status = 'revoked', revoked_at = $2, updated_at = $2
		WHERE org_id = $1 AND key_id = $3`, now, old.KeyID); err != nil {
		return nil, fmt.Errorf("personalkeys: rotate revoke old: %w", err)
	}
	if _, err := scoped.Exec(ctx, `
		INSERT INTO personal_api_keys
			(org_id, key_id, user_id, project_id, key_hash, last4, status, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, 'active', $7, $7)`,
		newID, sess.UserID, proj.ID, hash, last4, now); err != nil {
		return nil, fmt.Errorf("personalkeys: rotate insert new: %w", err)
	}
	newRow := &currentKeyRow{KeyID: newID, Last4: last4, Status: StatusActive, Hash: hash,
		CreatedAt: now, ProjectID: proj.ID, ProjectName: proj.Name}
	if err := s.audit.WriteTenantTx(ctx, tx, scope, audit.Event{
		Actor: sess.UserID, Action: ActionRotate, TargetType: TargetTypePersonalKey, TargetID: old.KeyID,
		Before: oldBefore, After: keyAuditFields(newRow, StatusActive, proj.ID),
		IP: in.IP, UserAgent: in.UserAgent,
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("personalkeys: rotate commit: %w", err)
	}
	if err := apikey.InvalidateAuthCache(ctx, s.rds, old.Hash, hash); err != nil {
		logx.WithContext(ctx).Errorf("personalkeys: invalidate auth cache on rotate: %v", err)
	}
	return &CreateOutput{Key: newRow.view(), Secret: plain}, nil
}

func (s *Service) invalidateAuthCache(ctx context.Context, hash string) {
	if err := apikey.InvalidateAuthCache(ctx, s.rds, hash); err != nil {
		logx.WithContext(ctx).Errorf("personalkeys: invalidate auth cache: %v", err)
	}
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}
