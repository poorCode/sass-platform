// Package keys implements the console API Key lifecycle
// (docs/api/console-api.md §2.4, §3, §4, §5, §7, §9; ADR-0001, ADR-0003;
// GLOSSARY.md API Key / Key Rotation; docs/architecture/console-identity.md
// §7; docs/operations/audit-and-privacy.md §1).
//
// An API key is `sk-` + 43 base62 characters (internal/apikey); only the
// SHA-256 hash and last 4 characters are stored, and the plaintext is returned
// exactly once on create and rotate (T-AUTH-01). The state machine is
// active ↔ disabled, revoked is terminal, and expires_at is informational:
// expiry is evaluated by the gateway without changing the stored status
// (T-AUTH-02). Each project may hold at most 20 non-revoked (active +
// disabled) keys (T-AUTH-04); rotation atomically creates a new key and
// revokes the old one in a single transaction. Keys and their owning project
// must belong to the session's current Organization; cross-Org or missing ids
// are 404 not_found. Writes on an archived project are 409 project_archived
// (T-ISO-05).
//
// Every key state change writes its audit event in the same transaction
// (before/after whitelisted to name/status/last4/expires_at — never the
// plaintext) and, after commit, deletes the gateway auth-cache entry
// `apikey:auth:<sha256>` so the change takes effect immediately (ADR-0003,
// T-AUTH-03).
package keys

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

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

const (
	// StatusActive, StatusDisabled and StatusRevoked are the api_keys.status values.
	StatusActive   = "active"
	StatusDisabled = "disabled"
	StatusRevoked  = "revoked"

	// MaxNonRevokedPerProject is the per-project limit on active + disabled
	// keys (GLOSSARY.md API Key, T-AUTH-04).
	MaxNonRevokedPerProject = 20
	// MaxExpiry is the longest allowed expires_at horizon (1 year, GLOSSARY.md).
	MaxExpiry = 365 * 24 * time.Hour
	// TargetTypeKey is the audit target_type for API-key events.
	TargetTypeKey = "api_key"
)

// Key is the API-key metadata view (GET /projects/:id/keys, PATCH /keys/:id,
// ...). It never contains the plaintext or the hash.
type Key struct {
	ID         string
	Name       string
	Last4      string
	Status     string
	ExpiresAt  *time.Time
	LastUsedAt *time.Time
	CreatedBy  string
	CreatedAt  time.Time
}

// CreateInput is the input of CreateKey.
type CreateInput struct {
	ProjectID string
	Name      string
	// ExpiresAt is an optional RFC 3339 timestamp: must be in the future and
	// at most 1 year after creation.
	ExpiresAt *string
	IP        string
	UserAgent string
}

// CreateOutput carries the key metadata and the one-time plaintext secret.
type CreateOutput struct {
	Key    Key
	Secret string
}

// ListInput is the input of ListKeys.
type ListInput struct {
	ProjectID string
	Limit     int
	Cursor    string
}

// KeyPage is one cursor-paginated page of keys.
type KeyPage struct {
	Items      []Key
	NextCursor *string
}

// RenameInput is the input of RenameKey.
type RenameInput struct {
	KeyID     string
	Name      string
	IP        string
	UserAgent string
}

// KeyActionInput is the input of DisableKey, EnableKey, RotateKey and
// RevokeKey.
type KeyActionInput struct {
	KeyID     string
	IP        string
	UserAgent string
}

// EventsInput is the input of KeyEvents.
type EventsInput struct {
	KeyID  string
	Limit  int
	Cursor string
}

// AuditEvent is one key audit event (GET /keys/:id/events), shaped like the
// console AuditEventItem.
type AuditEvent struct {
	EventID    string
	Actor      string
	Action     string
	TargetType string
	TargetID   string
	Before     map[string]any
	After      map[string]any
	IP         string
	UserAgent  string
	CreatedAt  time.Time
}

// EventPage is one cursor-paginated page of key audit events.
type EventPage struct {
	Items      []AuditEvent
	NextCursor *string
}

// Service implements the API-key use cases.
type Service struct {
	db    *sql.DB
	rds   *redis.Redis
	clk   clock.Clock
	audit *audit.Writer
}

// NewService creates the keys Service. rds may be nil (auth-cache invalidation
// becomes a no-op).
func NewService(db *sql.DB, rds *redis.Redis, clk clock.Clock) *Service {
	if clk == nil {
		clk = clock.System{}
	}
	return &Service{db: db, rds: rds, clk: clk, audit: audit.NewWriterWithNow(db, clk.Now)}
}

// lockedProject is the project row locked during a key write.
type lockedProject struct {
	ID     string
	Status string
}

// lockProject locks the project row inside tx (tenant-scoped) and returns it.
// Missing, soft-deleted or cross-org projects yield (nil, nil). Locking the
// project row serializes key creates/rotations against the 20-key limit and
// against project archive/delete.
func lockProject(ctx context.Context, tx *sql.Tx, scope tenant.Scope, projectID string) (*lockedProject, error) {
	var p lockedProject
	err := tenant.NewScoped(tx, scope).QueryRow(ctx, `
		SELECT id, status FROM projects
		WHERE org_id = $1 AND id = $2 AND deleted_at IS NULL
		FOR UPDATE`, projectID).Scan(&p.ID, &p.Status)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("keys: lock project: %w", err)
	}
	return &p, nil
}

// keyRow is a full api_keys row loaded inside a transaction.
type keyRow struct {
	ID        string
	ProjectID string
	Name      string
	Hash      string
	Last4     string
	Status    string
	ExpiresAt sql.NullTime
	LastUsed  sql.NullTime
	CreatedBy string
	CreatedAt time.Time
}

func (k keyRow) view() Key {
	v := Key{
		ID: k.ID, Name: k.Name, Last4: k.Last4, Status: k.Status,
		CreatedBy: k.CreatedBy, CreatedAt: k.CreatedAt,
	}
	if k.ExpiresAt.Valid {
		t := k.ExpiresAt.Time
		v.ExpiresAt = &t
	}
	if k.LastUsed.Valid {
		t := k.LastUsed.Time
		v.LastUsedAt = &t
	}
	return v
}

// lockKey loads and locks a non-deleted key in scope (org-scoped). Missing or
// cross-org keys yield (nil, nil). Updated rows are serialized per key.
func lockKey(ctx context.Context, tx *sql.Tx, scope tenant.Scope, keyID string) (*keyRow, error) {
	var k keyRow
	err := tenant.NewScoped(tx, scope).QueryRow(ctx, `
		SELECT key_id, project_id, name, key_hash, last4, status, expires_at, last_used_at, created_by, created_at
		FROM api_keys
		WHERE org_id = $1 AND key_id = $2 AND deleted_at IS NULL
		FOR UPDATE`, keyID).
		Scan(&k.ID, &k.ProjectID, &k.Name, &k.Hash, &k.Last4, &k.Status, &k.ExpiresAt, &k.LastUsed, &k.CreatedBy, &k.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("keys: lock key: %w", err)
	}
	return &k, nil
}

// projectStatusInTx reads the status of a non-deleted project in scope.
func projectStatusInTx(ctx context.Context, q tenant.Execer, scope tenant.Scope, projectID string) (string, bool, error) {
	var status string
	err := tenant.NewScoped(q, scope).QueryRow(ctx, `
		SELECT status FROM projects WHERE org_id = $1 AND id = $2 AND deleted_at IS NULL`, projectID).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("keys: load project status: %w", err)
	}
	return status, true, nil
}

// keyAuditFields returns the whitelisted before/after payload for a key.
func keyAuditFields(k *keyRow, status string) map[string]any {
	m := map[string]any{"name": k.Name, "status": status, "last4": k.Last4}
	if k.ExpiresAt.Valid {
		m["expires_at"] = k.ExpiresAt.Time.UTC().Format(time.RFC3339)
	}
	return m
}

// parseExpiry validates an optional expires_at value: RFC 3339, strictly in
// the future and at most MaxExpiry (1 year) after now.
func parseExpiry(raw *string, now time.Time) (sql.NullTime, error) {
	if raw == nil {
		return sql.NullTime{}, nil
	}
	s := strings.TrimSpace(*raw)
	if s == "" {
		return sql.NullTime{}, nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return sql.NullTime{}, apperror.ValidationFailed("expires_at", "expires_at must be an RFC 3339 timestamp")
	}
	t = t.UTC()
	if !t.After(now) {
		return sql.NullTime{}, apperror.ValidationFailed("expires_at", "expires_at must be in the future")
	}
	if t.After(now.Add(MaxExpiry)) {
		return sql.NullTime{}, apperror.ValidationFailed("expires_at", "expires_at must be at most 1 year from now")
	}
	return sql.NullTime{Time: t, Valid: true}, nil
}

// CreateKey creates an API key in a project (POST /projects/:id/keys):
//   - Owner/Admin/Developer (APIKeyWrite);
//   - project must exist in the session org and be active (archived ->
//     409 project_archived; cross-org/missing -> 404 not_found);
//   - name trimmed/required; expires_at optional RFC 3339, future, <= 1 year;
//   - at most 20 non-revoked (active + disabled) keys per project -> 409
//     conflict (serialized by locking the project row);
//   - stores only SHA-256 + last4, returns the plaintext once;
//   - audits api_key.created and invalidates any cached auth entry.
func (s *Service) CreateKey(ctx context.Context, sess *auth.Session, in CreateInput) (*CreateOutput, error) {
	if _, _, err := access.RequirePermission(ctx, s.db, sess, rbac.APIKeyWrite); err != nil {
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
	expiresAt, err := parseExpiry(in.ExpiresAt, now)
	if err != nil {
		return nil, err
	}
	plain, hash, last4 := apikey.Generate()
	keyID := ids.Real("key_")

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("keys: create begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	proj, err := lockProject(ctx, tx, scope, in.ProjectID)
	if err != nil {
		return nil, err
	}
	if proj == nil {
		return nil, apperror.NotFound()
	}
	if proj.Status == "archived" {
		return nil, apperror.New("project_archived", "")
	}
	if proj.Status != "active" {
		return nil, apperror.NotFound()
	}
	scoped := tenant.NewScoped(tx, scope)
	var nonRevoked int
	if err := scoped.QueryRow(ctx, `
		SELECT count(*) FROM api_keys
		WHERE org_id = $1 AND project_id = $2 AND status IN ('active', 'disabled') AND deleted_at IS NULL`,
		in.ProjectID).Scan(&nonRevoked); err != nil {
		return nil, fmt.Errorf("keys: count non-revoked: %w", err)
	}
	if nonRevoked >= MaxNonRevokedPerProject {
		return nil, apperror.Conflict("A project can have at most 20 non-revoked API keys.")
	}
	var exp any
	if expiresAt.Valid {
		exp = expiresAt.Time
	}
	// tenant.NewScoped prepends org_id as $1 for org-level scopes.
	if _, err := scoped.Exec(ctx, `
		INSERT INTO api_keys
			(org_id, key_id, project_id, name, key_hash, last4, status, expires_at, created_by, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, 'active', $7, $8, $9, $9)`,
		keyID, in.ProjectID, name, hash, last4, exp, sess.UserID, now); err != nil {
		return nil, fmt.Errorf("keys: create insert: %w", err)
	}
	row := &keyRow{ID: keyID, ProjectID: in.ProjectID, Name: name, Hash: hash, Last4: last4,
		Status: StatusActive, ExpiresAt: expiresAt, CreatedBy: sess.UserID, CreatedAt: now}
	if err := s.audit.WriteTenantTx(ctx, tx, scope, audit.Event{
		Actor: sess.UserID, Action: "api_key.created", TargetType: TargetTypeKey, TargetID: keyID,
		After: keyAuditFields(row, StatusActive),
		IP:    in.IP, UserAgent: in.UserAgent,
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("keys: create commit: %w", err)
	}
	s.invalidateAuthCache(ctx, hash)
	return &CreateOutput{Key: row.view(), Secret: plain}, nil
}

// ListKeys lists a project's non-deleted keys (GET /projects/:id/keys),
// newest first (created_at DESC, key_id DESC), cursor-paginated; metadata
// only, never the plaintext or hash. All roles may read. The project must
// exist in the session org and not be soft-deleted (404 otherwise); archived
// projects' keys remain readable.
func (s *Service) ListKeys(ctx context.Context, sess *auth.Session, in ListInput) (*KeyPage, error) {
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
	scoped := tenant.NewScoped(s.db, scope)
	_, found, err := projectStatusInTx(ctx, s.db, scope, in.ProjectID)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, apperror.NotFound()
	}

	rows, err := scoped.Query(ctx, `
		SELECT key_id, project_id, name, key_hash, last4, status, expires_at, last_used_at, created_by, created_at
		FROM api_keys
		WHERE org_id = $1 AND project_id = $2 AND deleted_at IS NULL
		  AND ($3::timestamptz IS NULL OR (created_at, key_id) < ($3, $4))
		ORDER BY created_at DESC, key_id DESC
		LIMIT $5`,
		in.ProjectID, nullableTime(cursorCreated), cursorID, limit+1)
	if err != nil {
		return nil, fmt.Errorf("keys: list: %w", err)
	}
	defer rows.Close()
	items := make([]Key, 0, limit)
	for rows.Next() {
		var k keyRow
		if err := rows.Scan(&k.ID, &k.ProjectID, &k.Name, &k.Hash, &k.Last4, &k.Status, &k.ExpiresAt, &k.LastUsed, &k.CreatedBy, &k.CreatedAt); err != nil {
			return nil, fmt.Errorf("keys: scan: %w", err)
		}
		items = append(items, k.view())
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("keys: list rows: %w", err)
	}
	var next *string
	if len(items) > limit {
		items = items[:limit]
		c := pagination.EncodeCursor(encodeTimeIDCursor(items[len(items)-1].CreatedAt, items[len(items)-1].ID))
		next = &c
	}
	return &KeyPage{Items: items, NextCursor: next}, nil
}

// RenameKey renames a key (PATCH /keys/:id): Owner/Admin/Developer
// (APIKeyWrite); archived project -> 409 project_archived; revoked key ->
// 409 invalid_state_transition; a same-name rename is a no-op without audit.
func (s *Service) RenameKey(ctx context.Context, sess *auth.Session, in RenameInput) (*Key, error) {
	if _, _, err := access.RequirePermission(ctx, s.db, sess, rbac.APIKeyWrite); err != nil {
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
		return nil, fmt.Errorf("keys: rename begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	proj, err := s.lockProjectOfKey(ctx, tx, scope, in.KeyID)
	if err != nil {
		return nil, err
	}
	if proj == nil {
		return nil, apperror.NotFound()
	}
	if proj.Status == "archived" {
		return nil, apperror.New("project_archived", "")
	}
	k, err := lockKey(ctx, tx, scope, in.KeyID)
	if err != nil {
		return nil, err
	}
	if k == nil {
		return nil, apperror.NotFound()
	}
	if k.Status == StatusRevoked {
		return nil, apperror.New("invalid_state_transition", "")
	}
	if k.Name == name {
		return ptrKey(k.view()), nil
	}
	before := keyAuditFields(k, k.Status)
	if _, err := tenant.NewScoped(tx, scope).Exec(ctx, `
		UPDATE api_keys SET name = $2, updated_at = $3
		WHERE org_id = $1 AND key_id = $4`, name, now, in.KeyID); err != nil {
		return nil, fmt.Errorf("keys: rename update: %w", err)
	}
	k.Name = name
	if err := s.audit.WriteTenantTx(ctx, tx, scope, audit.Event{
		Actor: sess.UserID, Action: "api_key.renamed", TargetType: TargetTypeKey, TargetID: in.KeyID,
		Before: before, After: keyAuditFields(k, k.Status),
		IP: in.IP, UserAgent: in.UserAgent,
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("keys: rename commit: %w", err)
	}
	return ptrKey(k.view()), nil
}

// lockProjectOfKey resolves the project owning keyID (org-scoped) and locks
// the project row. Cross-org/missing/deleted keys or projects return (nil, nil).
func (s *Service) lockProjectOfKey(ctx context.Context, tx *sql.Tx, scope tenant.Scope, keyID string) (*lockedProject, error) {
	var projectID string
	err := tenant.NewScoped(tx, scope).QueryRow(ctx, `
		SELECT project_id FROM api_keys
		WHERE org_id = $1 AND key_id = $2 AND deleted_at IS NULL`, keyID).Scan(&projectID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("keys: resolve key project: %w", err)
	}
	return lockProject(ctx, tx, scope, projectID)
}

// DisableKey transitions active → disabled (POST /keys/:id/disable):
// Owner/Admin/Developer; archived project -> 409 project_archived; revoked ->
// 409 invalid_state_transition; already disabled is a no-op; audits
// api_key.disabled and invalidates the auth cache.
func (s *Service) DisableKey(ctx context.Context, sess *auth.Session, in KeyActionInput) (*Key, error) {
	return s.transition(ctx, sess, in, StatusDisabled, "api_key.disabled")
}

// EnableKey transitions disabled → active (POST /keys/:id/enable): same
// preconditions as DisableKey; audits api_key.enabled and invalidates the
// auth cache.
func (s *Service) EnableKey(ctx context.Context, sess *auth.Session, in KeyActionInput) (*Key, error) {
	return s.transition(ctx, sess, in, StatusActive, "api_key.enabled")
}

func (s *Service) transition(ctx context.Context, sess *auth.Session, in KeyActionInput, target, action string) (*Key, error) {
	if _, _, err := access.RequirePermission(ctx, s.db, sess, rbac.APIKeyWrite); err != nil {
		return nil, err
	}
	scope, err := access.ScopeFor(sess)
	if err != nil {
		return nil, err
	}
	now := s.clk.Now()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("keys: transition begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	proj, err := s.lockProjectOfKey(ctx, tx, scope, in.KeyID)
	if err != nil {
		return nil, err
	}
	if proj == nil {
		return nil, apperror.NotFound()
	}
	if proj.Status == "archived" {
		return nil, apperror.New("project_archived", "")
	}
	k, err := lockKey(ctx, tx, scope, in.KeyID)
	if err != nil {
		return nil, err
	}
	if k == nil {
		return nil, apperror.NotFound()
	}
	if k.Status == StatusRevoked {
		return nil, apperror.New("invalid_state_transition", "")
	}
	if k.Status == target {
		// Idempotent no-op: return the key unchanged, no audit, but re-evict
		// any stale auth cache entry.
		s.invalidateAuthCache(ctx, k.Hash)
		return ptrKey(k.view()), nil
	}
	before := keyAuditFields(k, k.Status)
	if _, err := tenant.NewScoped(tx, scope).Exec(ctx, `
		UPDATE api_keys SET status = $2, updated_at = $3
		WHERE org_id = $1 AND key_id = $4`, target, now, in.KeyID); err != nil {
		return nil, fmt.Errorf("keys: transition update: %w", err)
	}
	if err := s.audit.WriteTenantTx(ctx, tx, scope, audit.Event{
		Actor: sess.UserID, Action: action, TargetType: TargetTypeKey, TargetID: in.KeyID,
		Before: before, After: keyAuditFields(k, target),
		IP: in.IP, UserAgent: in.UserAgent,
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("keys: transition commit: %w", err)
	}
	s.invalidateAuthCache(ctx, k.Hash)
	k.Status = target
	return ptrKey(k.view()), nil
}

// RotateKey atomically creates a replacement key and revokes the old key
// (POST /keys/:id/rotate, T-AUTH-04): Owner/Admin/Developer; archived project
// -> 409 project_archived; cross-org/missing -> 404; revoked old key -> 409
// invalid_state_transition. The new key inherits the old key's name and
// expires_at, is created in the same transaction, and the old key is revoked
// (no grace period). The response carries the new plaintext once; both keys'
// audit events and auth-cache invalidations are written.
func (s *Service) RotateKey(ctx context.Context, sess *auth.Session, in KeyActionInput) (*CreateOutput, error) {
	if _, _, err := access.RequirePermission(ctx, s.db, sess, rbac.APIKeyWrite); err != nil {
		return nil, err
	}
	scope, err := access.ScopeFor(sess)
	if err != nil {
		return nil, err
	}
	now := s.clk.Now()
	plain, hash, last4 := apikey.Generate()
	newID := ids.Real("key_")

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("keys: rotate begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	proj, err := s.lockProjectOfKey(ctx, tx, scope, in.KeyID)
	if err != nil {
		return nil, err
	}
	if proj == nil {
		return nil, apperror.NotFound()
	}
	if proj.Status == "archived" {
		return nil, apperror.New("project_archived", "")
	}
	old, err := lockKey(ctx, tx, scope, in.KeyID)
	if err != nil {
		return nil, err
	}
	if old == nil {
		return nil, apperror.NotFound()
	}
	if old.Status == StatusRevoked {
		return nil, apperror.New("invalid_state_transition", "")
	}
	oldBefore := keyAuditFields(old, old.Status)

	// Revoke old key (terminal).
	if _, err := tenant.NewScoped(tx, scope).Exec(ctx, `
		UPDATE api_keys SET status = 'revoked', revoked_at = $2, updated_at = $2
		WHERE org_id = $1 AND key_id = $3`, now, in.KeyID); err != nil {
		return nil, fmt.Errorf("keys: rotate revoke old: %w", err)
	}
	// Create replacement key inheriting name and expires_at.
	var exp any
	if old.ExpiresAt.Valid {
		exp = old.ExpiresAt.Time
	}
	scoped := tenant.NewScoped(tx, scope)
	if _, err := scoped.Exec(ctx, `
		INSERT INTO api_keys
			(org_id, key_id, project_id, name, key_hash, last4, status, expires_at, created_by, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, 'active', $7, $8, $9, $9)`,
		newID, old.ProjectID, old.Name, hash, last4, exp, sess.UserID, now); err != nil {
		return nil, fmt.Errorf("keys: rotate insert new: %w", err)
	}
	newRow := &keyRow{ID: newID, ProjectID: old.ProjectID, Name: old.Name, Hash: hash, Last4: last4,
		Status: StatusActive, ExpiresAt: old.ExpiresAt, CreatedBy: sess.UserID, CreatedAt: now}
	newAfter := keyAuditFields(newRow, StatusActive)

	// api_key.rotated on the old key: before = old key, after = replacement.
	if err := s.audit.WriteTenantTx(ctx, tx, scope, audit.Event{
		Actor: sess.UserID, Action: "api_key.rotated", TargetType: TargetTypeKey, TargetID: in.KeyID,
		Before: oldBefore, After: newAfter,
		IP: in.IP, UserAgent: in.UserAgent,
	}); err != nil {
		return nil, err
	}
	// api_key.created on the replacement key.
	if err := s.audit.WriteTenantTx(ctx, tx, scope, audit.Event{
		Actor: sess.UserID, Action: "api_key.created", TargetType: TargetTypeKey, TargetID: newID,
		After: newAfter,
		IP:    in.IP, UserAgent: in.UserAgent,
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("keys: rotate commit: %w", err)
	}
	if err := apikey.InvalidateAuthCache(ctx, s.rds, old.Hash, hash); err != nil {
		logx.WithContext(ctx).Errorf("keys: invalidate auth cache on rotate: %v", err)
	}
	return &CreateOutput{Key: newRow.view(), Secret: plain}, nil
}

// RevokeKey revokes a key (DELETE /keys/:id): Owner/Admin/Developer; archived
// project -> 409 project_archived; cross-org/missing -> 404; revoked is
// terminal and revoking an already-revoked key is an idempotent no-op without
// audit; audits api_key.revoked and invalidates the auth cache.
func (s *Service) RevokeKey(ctx context.Context, sess *auth.Session, in KeyActionInput) error {
	if _, _, err := access.RequirePermission(ctx, s.db, sess, rbac.APIKeyWrite); err != nil {
		return err
	}
	scope, err := access.ScopeFor(sess)
	if err != nil {
		return err
	}
	now := s.clk.Now()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("keys: revoke begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	proj, err := s.lockProjectOfKey(ctx, tx, scope, in.KeyID)
	if err != nil {
		return err
	}
	if proj == nil {
		return apperror.NotFound()
	}
	if proj.Status == "archived" {
		return apperror.New("project_archived", "")
	}
	k, err := lockKey(ctx, tx, scope, in.KeyID)
	if err != nil {
		return err
	}
	if k == nil {
		return apperror.NotFound()
	}
	if k.Status == StatusRevoked {
		s.invalidateAuthCache(ctx, k.Hash)
		return nil
	}
	before := keyAuditFields(k, k.Status)
	if _, err := tenant.NewScoped(tx, scope).Exec(ctx, `
		UPDATE api_keys SET status = 'revoked', revoked_at = $2, updated_at = $2
		WHERE org_id = $1 AND key_id = $3`, now, in.KeyID); err != nil {
		return fmt.Errorf("keys: revoke update: %w", err)
	}
	if err := s.audit.WriteTenantTx(ctx, tx, scope, audit.Event{
		Actor: sess.UserID, Action: "api_key.revoked", TargetType: TargetTypeKey, TargetID: in.KeyID,
		Before: before, After: keyAuditFields(k, StatusRevoked),
		IP: in.IP, UserAgent: in.UserAgent,
	}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("keys: revoke commit: %w", err)
	}
	s.invalidateAuthCache(ctx, k.Hash)
	return nil
}

// KeyEvents returns the audit events targeting keyID (GET /keys/:id/events):
// Owner/Admin only (AuditRead); 404 for a cross-org/missing/soft-deleted key;
// newest first (created_at DESC, event_id DESC) with cursor pagination. The
// event payload is the redacted before/after stored at write time.
func (s *Service) KeyEvents(ctx context.Context, sess *auth.Session, in EventsInput) (*EventPage, error) {
	if _, _, err := access.RequirePermission(ctx, s.db, sess, rbac.AuditRead); err != nil {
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
	scoped := tenant.NewScoped(s.db, scope)
	// The key must exist in this org (and not be soft-deleted).
	var one int
	err = scoped.QueryRow(ctx, `
		SELECT 1 FROM api_keys WHERE org_id = $1 AND key_id = $2 AND deleted_at IS NULL`, in.KeyID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NotFound()
	}
	if err != nil {
		return nil, fmt.Errorf("keys: events check key: %w", err)
	}
	rows, err := scoped.Query(ctx, `
		SELECT event_id, actor, action, target_type, target_id, before, after, coalesce(ip, ''), coalesce(user_agent, ''), created_at
		FROM audit_events
		WHERE org_id = $1 AND target_type = 'api_key' AND target_id = $2
		  AND ($3::timestamptz IS NULL OR (created_at, event_id) < ($3, $4))
		ORDER BY created_at DESC, event_id DESC
		LIMIT $5`,
		in.KeyID, nullableTime(cursorCreated), cursorID, limit+1)
	if err != nil {
		return nil, fmt.Errorf("keys: events query: %w", err)
	}
	defer rows.Close()
	items := make([]AuditEvent, 0, limit)
	for rows.Next() {
		var ev AuditEvent
		var before, after sql.NullString
		if err := rows.Scan(&ev.EventID, &ev.Actor, &ev.Action, &ev.TargetType, &ev.TargetID,
			&before, &after, &ev.IP, &ev.UserAgent, &ev.CreatedAt); err != nil {
			return nil, fmt.Errorf("keys: events scan: %w", err)
		}
		ev.Before = decodeAuditMap(before)
		ev.After = decodeAuditMap(after)
		items = append(items, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("keys: events rows: %w", err)
	}
	var next *string
	if len(items) > limit {
		items = items[:limit]
		c := pagination.EncodeCursor(encodeTimeIDCursor(items[len(items)-1].CreatedAt, items[len(items)-1].EventID))
		next = &c
	}
	return &EventPage{Items: items, NextCursor: next}, nil
}

func decodeAuditMap(v sql.NullString) map[string]any {
	out := map[string]any{}
	if !v.Valid || v.String == "" {
		return out
	}
	if err := json.Unmarshal([]byte(v.String), &out); err != nil || out == nil {
		return map[string]any{}
	}
	return out
}

func (s *Service) invalidateAuthCache(ctx context.Context, hash string) {
	if err := apikey.InvalidateAuthCache(ctx, s.rds, hash); err != nil {
		logx.WithContext(ctx).Errorf("keys: invalidate auth cache: %v", err)
	}
}

func ptrKey(k Key) *Key { return &k }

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
