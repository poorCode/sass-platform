// Package sessionstore implements the opaque session-token store shared by the
// console and ops identities (ADR-0013, ADR-0020; docs/architecture/
// console-identity.md §3-§5; docs/architecture/ops-console.md §3.3).
//
// An identity supplies a Spec — its own session table, user column, Redis key
// prefix and default idle TTL — plus two read hooks for its identity-specific
// authorization state. Each identity keeps its own table, cookie name and
// Redis prefix (ADR-0020); the session protocol lives here once: the 256-bit
// opaque token, the Redis hot-path snapshot with sliding renewal, PostgreSQL
// as the authoritative row, the negative cache and the fallback to PG on a
// cache miss.
package sessionstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/clientinfo"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/token"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// Token is a freshly issued session's plaintext token and metadata.
type Token struct {
	Token     string
	TokenHash string
	SessionID string
	UserID    string
	CSRF      string
	ExpiresAt time.Time
	// MaxAge is the cookie lifetime in seconds (the absolute TTL).
	MaxAge int
}

// Execer is the ExecContext surface shared by *sql.DB and *sql.Tx.
type Execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// CreateParams is the input of Create / CreateTx.
type CreateParams struct {
	UserID string
	// OrgID is stored as current_org_id when the Spec has HasOrgColumn (console
	// sessions); ignored otherwise.
	OrgID       string
	IP          string
	UserAgent   string
	Now         time.Time
	IdleTTL     time.Duration
	AbsoluteTTL time.Duration
}

// Record is the validated session: the session columns plus the live
// authorization state returned by the Spec's read hooks. Org fields stay zero
// for identities without an organization context (ops).
type Record struct {
	SessionID         string
	TokenHash         string
	UserID            string
	Email             string
	UserStatus        string
	OrgID             string
	OrgName           string
	OrgStatus         string
	OrgCreatedAt      time.Time
	Role              string
	CreatedAt         time.Time
	IdleExpiresAt     time.Time
	AbsoluteExpiresAt time.Time
}

// Live is the live authorization state of a cached session snapshot returned
// by Spec.LoadLive. A nil *Live means the session is no longer valid.
type Live struct {
	Email        string
	UserStatus   string
	OrgID        string
	OrgName      string
	OrgStatus    string
	OrgCreatedAt time.Time
	Role         string
}

// Full is the full session row plus live state loaded from PostgreSQL on a
// cache miss by Spec.LoadFull. A nil *Full means no session row matches.
type Full struct {
	SessionID    string
	UserID       string
	Email        string
	UserStatus   string
	Revoked      bool
	OrgID        string
	OrgName      string
	OrgStatus    string
	OrgCreatedAt time.Time
	Role         string
	// Retry tells the store to drop the cache and revalidate (the identity
	// switched the session to another organization and the row changed).
	Retry             bool
	CreatedAt         time.Time
	IdleExpiresAt     time.Time
	AbsoluteExpiresAt time.Time
}

// Spec parameterizes the shared store for one identity.
type Spec struct {
	// Table is the session table ("sessions" or "ops_sessions").
	Table string
	// UserColumn is the owning-user column on Table ("user_id" or "ops_user_id").
	UserColumn string
	// HasOrgColumn is true when Table carries current_org_id (console sessions).
	HasOrgColumn bool
	// RedisPrefix namespaces the Redis snapshot keys ("session:" or "ops_session:").
	RedisPrefix string
	// DefaultIdleTTL is used when the store is constructed without a positive idle TTL.
	DefaultIdleTTL time.Duration
	// LoadLive loads the live authorization state for a cached snapshot.
	// Return (nil, nil) when the session is no longer valid.
	LoadLive func(ctx context.Context, st *Store, hash string, cached *Record) (*Live, error)
	// LoadFull loads the full session row plus live state on a cache miss.
	// Return (nil, nil) when no session row matches hash.
	LoadFull func(ctx context.Context, st *Store, hash string) (*Full, error)
}

// Store is the session store for one identity.
type Store struct {
	rds          *redis.Redis
	db           *sql.DB
	clk          clock.Clock
	idleTTL      time.Duration
	fallbackHook func()
	spec         Spec
}

// New returns a Store for spec. db, rds, clk and fallbackHook may be nil; a
// nil Redis client disables the hot-path snapshot and fallback counting.
func New(db *sql.DB, rds *redis.Redis, clk clock.Clock, idleTTL time.Duration, spec Spec, fallbackHook func()) *Store {
	if clk == nil {
		clk = clock.System{}
	}
	if idleTTL <= 0 {
		idleTTL = spec.DefaultIdleTTL
	}
	if idleTTL <= 0 {
		idleTTL = 2 * time.Hour
	}
	return &Store{rds: rds, db: db, clk: clk, idleTTL: idleTTL, fallbackHook: fallbackHook, spec: spec}
}

// DB exposes the store's database handle to the Spec read hooks.
func (s *Store) DB() *sql.DB { return s.db }

// Key returns the Redis snapshot key for a token hash.
func (s *Store) Key(hash string) string { return s.spec.RedisPrefix + hash }

func (s *Store) noteFallback() {
	if s.fallbackHook != nil {
		s.fallbackHook()
	}
}

// redisValue is the JSON payload cached in Redis: the session identity and
// expiry; the live authorization state is never part of the snapshot.
type redisValue struct {
	SessionID         string    `json:"session_id"`
	UserID            string    `json:"user_id"`
	OrgID             string    `json:"current_org_id,omitempty"`
	CreatedAt         time.Time `json:"created_at"`
	LastSeenAt        time.Time `json:"last_seen_at"`
	IdleExpiresAt     time.Time `json:"idle_expires_at"`
	AbsoluteExpiresAt time.Time `json:"absolute_expires_at"`
}

// Create inserts a session row through the database and caches its snapshot.
func (s *Store) Create(ctx context.Context, p CreateParams) (*Token, error) {
	return s.CreateTx(ctx, s.db, p)
}

// CreateTx inserts the session row using q (the caller's transaction, or the
// DB) and caches the session snapshot in Redis.
func (s *Store) CreateTx(ctx context.Context, q Execer, p CreateParams) (*Token, error) {
	plain, hash := token.GenerateOpaqueToken()
	sessionID := ids.Real("sess_")
	abs := p.Now.Add(p.AbsoluteTTL)
	idle := p.Now.Add(p.IdleTTL)
	ua := clientinfo.TruncateUserAgent(p.UserAgent)

	var err error
	if s.spec.HasOrgColumn {
		_, err = q.ExecContext(ctx, `INSERT INTO `+s.spec.Table+`
			(session_id, token_hash, `+s.spec.UserColumn+`, current_org_id, created_at, last_seen_at, idle_expires_at, absolute_expires_at, ip, user_agent)
			VALUES ($1, $2, $3, $4, $5, $5, $6, $7, NULLIF($8, ''), NULLIF($9, ''))`,
			sessionID, hash, p.UserID, p.OrgID, p.Now, idle, abs, p.IP, ua)
	} else {
		_, err = q.ExecContext(ctx, `INSERT INTO `+s.spec.Table+`
			(session_id, token_hash, `+s.spec.UserColumn+`, created_at, last_seen_at, idle_expires_at, absolute_expires_at, ip, user_agent)
			VALUES ($1, $2, $3, $4, $4, $5, $6, NULLIF($7, ''), NULLIF($8, ''))`,
			sessionID, hash, p.UserID, p.Now, idle, abs, p.IP, ua)
	}
	if err != nil {
		return nil, fmt.Errorf("sessionstore: insert: %w", err)
	}

	val := redisValue{
		SessionID: sessionID, UserID: p.UserID,
		CreatedAt: p.Now, LastSeenAt: p.Now, IdleExpiresAt: idle, AbsoluteExpiresAt: abs,
	}
	if s.spec.HasOrgColumn {
		val.OrgID = p.OrgID
	}
	// Cache after the insert succeeds: a tx rollback after this point is
	// still bounded by the 401 path (PG row missing -> revoked).
	s.cache(ctx, hash, val, p.AbsoluteTTL)
	return &Token{
		Token: plain, TokenHash: hash, SessionID: sessionID,
		UserID: p.UserID, ExpiresAt: abs, MaxAge: int(p.AbsoluteTTL.Seconds()),
	}, nil
}

func (s *Store) cache(ctx context.Context, hash string, val redisValue, ttl time.Duration) {
	if s.rds == nil {
		return
	}
	secs := int(ttl.Seconds())
	if secs < 1 {
		secs = 1
	}
	if b, err := json.Marshal(val); err == nil {
		_ = s.rds.SetexCtx(ctx, s.Key(hash), string(b), secs)
	}
}

// DropCache removes the Redis snapshot for a token hash.
func (s *Store) DropCache(ctx context.Context, hash string) {
	if s.rds == nil {
		return
	}
	_, _ = s.rds.DelCtx(ctx, s.Key(hash))
}

// DropUserCache removes the Redis snapshots of every session of userID
// (including just-revoked rows).
func (s *Store) DropUserCache(ctx context.Context, userID string) {
	if s.rds == nil || s.db == nil {
		return
	}
	rows, err := s.db.QueryContext(ctx, `SELECT token_hash FROM `+s.spec.Table+` WHERE `+s.spec.UserColumn+` = $1`, userID)
	if err != nil {
		return
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var h string
		if rows.Scan(&h) == nil {
			keys = append(keys, s.Key(h))
		}
	}
	if len(keys) > 0 {
		_, _ = s.rds.DelCtx(ctx, keys...)
	}
}

// Revoke marks the session revoked in PostgreSQL and removes its Redis
// snapshot.
func (s *Store) Revoke(ctx context.Context, hash string) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE `+s.spec.Table+` SET revoked_at = $1 WHERE token_hash = $2 AND revoked_at IS NULL`, s.clk.Now(), hash); err != nil {
		return fmt.Errorf("sessionstore: revoke: %w", err)
	}
	if s.rds != nil {
		_, _ = s.rds.DelCtx(ctx, s.Key(hash))
	}
	return nil
}

// RevokeUser revokes every active session of userID in PostgreSQL and removes
// their Redis snapshots. It returns the revoked token hashes.
func (s *Store) RevokeUser(ctx context.Context, userID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `UPDATE `+s.spec.Table+` SET revoked_at = $1 WHERE `+s.spec.UserColumn+` = $2 AND revoked_at IS NULL RETURNING token_hash`, s.clk.Now(), userID)
	if err != nil {
		return nil, fmt.Errorf("sessionstore: revoke user: %w", err)
	}
	defer rows.Close()
	var hashes []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, err
		}
		hashes = append(hashes, h)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if s.rds != nil && len(hashes) > 0 {
		keys := make([]string, len(hashes))
		for i, h := range hashes {
			keys[i] = s.Key(h)
		}
		_, _ = s.rds.DelCtx(ctx, keys...)
	}
	return hashes, nil
}

// SetCurrentOrg updates the session's current_org_id (console sessions only)
// and is a no-op when the Spec has no org column.
func (s *Store) SetCurrentOrg(ctx context.Context, sessionID, orgID string) error {
	if !s.spec.HasOrgColumn {
		return nil
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE `+s.spec.Table+` SET current_org_id = $1 WHERE session_id = $2`, orgID, sessionID); err != nil {
		return fmt.Errorf("sessionstore: set current org: %w", err)
	}
	return nil
}

// Validate checks the session. The Redis snapshot is the hot-path source for
// session identity and expiry; the Spec's LoadLive hook supplies the live
// authorization state (status, membership, role) so disabling a user, removing
// a membership or suspending an org takes effect immediately. On a Redis miss
// or error the full session is reloaded from PG (LoadFull), the fallback hook
// fires and the snapshot is refilled. Sliding renewal updates both PG and
// Redis.
func (s *Store) Validate(ctx context.Context, hash string) (*Record, error) {
	now := s.clk.Now()
	cached, looked := s.lookupRedis(ctx, hash)
	if looked && cached == nil {
		// Negative cache: session is revoked/expired.
		return nil, apperror.Unauthenticated()
	}
	if cached != nil {
		// Hot path: expiry comes from the Redis snapshot.
		if !now.Before(cached.AbsoluteExpiresAt) || !now.Before(cached.IdleExpiresAt) {
			s.DropCache(ctx, hash)
			return nil, apperror.Unauthenticated()
		}
		seed := &Record{SessionID: cached.SessionID, UserID: cached.UserID, OrgID: cached.OrgID}
		live, err := s.spec.LoadLive(ctx, s, hash, seed)
		if err != nil {
			return nil, err
		}
		if live == nil {
			s.DropCache(ctx, hash)
			return nil, apperror.Unauthenticated()
		}
		orgID := cached.OrgID
		if !s.spec.HasOrgColumn {
			orgID = ""
		} else if live.OrgID != "" && live.OrgID != cached.OrgID {
			// Forced switch: the current membership was removed but another
			// active membership exists (console-identity §4).
			orgID = live.OrgID
			cached.OrgID = orgID
		}
		rec := &Record{
			SessionID:         cached.SessionID,
			TokenHash:         hash,
			UserID:            cached.UserID,
			Email:             live.Email,
			UserStatus:        live.UserStatus,
			OrgID:             orgID,
			OrgName:           live.OrgName,
			OrgStatus:         live.OrgStatus,
			OrgCreatedAt:      live.OrgCreatedAt,
			Role:              live.Role,
			CreatedAt:         cached.CreatedAt,
			IdleExpiresAt:     cached.IdleExpiresAt,
			AbsoluteExpiresAt: cached.AbsoluteExpiresAt,
		}
		return s.renew(ctx, hash, cached, rec, now)
	}

	// Miss / Redis unavailable: reload the full session from PG and count the
	// fallback.
	s.noteFallback()
	full, err := s.spec.LoadFull(ctx, s, hash)
	if err != nil {
		return nil, err
	}
	if full == nil {
		s.setNegativeCache(ctx, hash)
		return nil, apperror.Unauthenticated()
	}
	if full.Revoked || full.UserStatus != "active" {
		s.DropCache(ctx, hash)
		return nil, apperror.Unauthenticated()
	}
	if full.Retry {
		// The identity switched the session's organization; reload through
		// the normal path (recomputes the org fields/role).
		s.DropCache(ctx, hash)
		return s.Validate(ctx, hash)
	}
	if !now.Before(full.AbsoluteExpiresAt) || !now.Before(full.IdleExpiresAt) {
		s.DropCache(ctx, hash)
		return nil, apperror.Unauthenticated()
	}
	val := redisValue{
		SessionID: full.SessionID, UserID: full.UserID,
		CreatedAt: full.CreatedAt, LastSeenAt: now,
		IdleExpiresAt: full.IdleExpiresAt, AbsoluteExpiresAt: full.AbsoluteExpiresAt,
	}
	orgID := full.OrgID
	if s.spec.HasOrgColumn {
		val.OrgID = orgID
	} else {
		orgID = ""
	}
	rec := &Record{
		SessionID:         full.SessionID,
		TokenHash:         hash,
		UserID:            full.UserID,
		Email:             full.Email,
		UserStatus:        full.UserStatus,
		OrgID:             orgID,
		OrgName:           full.OrgName,
		OrgStatus:         full.OrgStatus,
		OrgCreatedAt:      full.OrgCreatedAt,
		Role:              full.Role,
		CreatedAt:         full.CreatedAt,
		IdleExpiresAt:     full.IdleExpiresAt,
		AbsoluteExpiresAt: full.AbsoluteExpiresAt,
	}
	return s.renew(ctx, hash, &val, rec, now)
}

// renew applies sliding renewal: idle expiry slides to min(now+IdleTTL,
// absolute), persisted to PG and refreshed in the Redis snapshot.
func (s *Store) renew(ctx context.Context, hash string, cached *redisValue, rec *Record, now time.Time) (*Record, error) {
	newIdle := now.Add(s.idleTTL)
	if newIdle.After(rec.AbsoluteExpiresAt) {
		newIdle = rec.AbsoluteExpiresAt
	}
	if newIdle.After(rec.IdleExpiresAt) {
		if _, err := s.db.ExecContext(ctx, `UPDATE `+s.spec.Table+` SET last_seen_at = $1, idle_expires_at = $2 WHERE session_id = $3`, now, newIdle, rec.SessionID); err != nil {
			return nil, fmt.Errorf("sessionstore: renew: %w", err)
		}
		rec.IdleExpiresAt = newIdle
		cached.IdleExpiresAt = newIdle
	}
	cached.LastSeenAt = now
	ttl := rec.AbsoluteExpiresAt.Sub(now)
	if ttl < time.Second {
		ttl = time.Second
	}
	s.cache(ctx, hash, *cached, ttl)
	return rec, nil
}

// lookupRedis returns (value, true) when Redis answered; (nil, true) when the
// session is known-invalid via negative cache; (nil, false) when Redis is
// unavailable (fall back to PG).
func (s *Store) lookupRedis(ctx context.Context, hash string) (*redisValue, bool) {
	if s.rds == nil {
		return nil, false
	}
	raw, err := s.rds.GetCtx(ctx, s.Key(hash))
	if err != nil {
		// Redis unavailable: PG fallback.
		return nil, false
	}
	if raw == "" {
		// Missing: could be evicted/expired or revoked; PG is authoritative.
		return nil, false
	}
	if raw == "null" {
		return nil, true
	}
	var v redisValue
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return nil, false
	}
	return &v, true
}

func (s *Store) setNegativeCache(ctx context.Context, hash string) {
	if s.rds == nil {
		return
	}
	_ = s.rds.SetexCtx(ctx, s.Key(hash), "null", 5)
}

// ErrNilDB is returned when a store without a database is asked to write.
var ErrNilDB = errors.New("sessionstore: nil database")
