package auth

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/token"
	"github.com/zeromicro/go-zero/core/logc"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// Principal is the authenticated API-key identity carried through the request
// pipeline.
type Principal struct {
	KeyID     string
	ProjectID string
	OrgID     string
}

// Config configures the auth cache TTLs (T-AUTH-03).
type Config struct {
	// CacheTTL is the positive cache TTL (default 60s).
	CacheTTL time.Duration
	// NegativeTTL is the negative cache TTL (default 5s).
	NegativeTTL time.Duration
}

// HashToken returns the hex SHA-256 of an API key plaintext (the api_keys
// key_hash column). It is the same hashing used by internal/token.
func HashToken(tok string) string { return token.HashSecret(tok) }

// Authenticator performs API-key authentication with the Redis auth cache and
// PostgreSQL fallback.
type Authenticator struct {
	db  *sql.DB
	rds *redis.Redis
	cfg Config
	clk clock.Clock
}

// New returns an Authenticator. rds may be nil (cache disabled); clk nil uses
// clock.System.
func New(db *sql.DB, rds *redis.Redis, cfg Config, clk clock.Clock) *Authenticator {
	if cfg.CacheTTL <= 0 {
		cfg.CacheTTL = 60 * time.Second
	}
	if cfg.NegativeTTL <= 0 {
		cfg.NegativeTTL = 5 * time.Second
	}
	if clk == nil {
		clk = clock.System{}
	}
	return &Authenticator{db: db, rds: rds, cfg: cfg, clk: clk}
}

// Authenticate validates the Authorization header value ("Bearer sk-...").
// It returns either the authenticated Principal or a platform /v1 error:
// 401 missing_api_key / invalid_api_key / api_key_revoked / api_key_disabled /
// api_key_expired, 403 project_archived / organization_suspended, or
// 503 service_unavailable when the cache misses and PG is unreachable
// (fail-closed).
func (a *Authenticator) Authenticate(ctx context.Context, authHeader string) (Principal, *apperror.Error) {
	tok, ok := parseBearer(authHeader)
	if !ok {
		return Principal{}, apperror.NewV1("missing_api_key", "")
	}
	if !strings.HasPrefix(tok, "sk-") {
		return Principal{}, apperror.NewV1("invalid_api_key", "")
	}
	hash := HashToken(tok)

	if entry, hit := a.readCache(ctx, hash); hit {
		return decide(entry, a.clk.Now())
	}

	entry, err := a.loadPG(ctx, hash)
	if err != nil {
		logc.Errorw(ctx, "api key lookup failed", logc.Field("error", err))
		return Principal{}, apperror.NewV1("service_unavailable", "")
	}
	a.writeCache(ctx, hash, entry)
	if !entry.NotFound {
		a.touchLastUsed(ctx, entry.KeyID)
	}
	return decide(entry, a.clk.Now())
}

// parseBearer extracts the token from "Bearer <token>" (scheme matching is
// case-insensitive per RFC 7235). It rejects missing or malformed headers.
func parseBearer(h string) (string, bool) {
	const prefix = "bearer "
	if len(h) <= len(prefix) || !strings.EqualFold(h[:len(prefix)], prefix) {
		return "", false
	}
	tok := strings.TrimSpace(h[len(prefix):])
	if tok == "" || strings.ContainsAny(tok, " \t\r\n") {
		return "", false
	}
	return tok, true
}

// readCache performs the single Redis GET. A hit returns the decoded entry; a
// miss, decode failure or Redis error returns hit=false so the caller falls
// back to PG.
func (a *Authenticator) readCache(ctx context.Context, hash string) (CacheEntry, bool) {
	if a.rds == nil {
		return CacheEntry{}, false
	}
	raw, err := a.rds.GetCtx(ctx, CacheKey(hash))
	if err != nil {
		logc.Errorw(ctx, "api key auth cache read failed", logc.Field("error", err))
		return CacheEntry{}, false
	}
	if raw == "" {
		return CacheEntry{}, false
	}
	return decodeCacheEntry(raw)
}

// writeCache stores entry in Redis with the positive or negative TTL. Write
// failures are ignored (the cache is an optimisation over authoritative PG).
func (a *Authenticator) writeCache(ctx context.Context, hash string, entry CacheEntry) {
	if a.rds == nil {
		return
	}
	val, err := entry.encode()
	if err != nil {
		return
	}
	ttl := a.cfg.CacheTTL
	if entry.NotFound {
		ttl = a.cfg.NegativeTTL
	}
	secs := int(ttl / time.Second)
	if secs < 1 {
		secs = 1
	}
	if err := a.rds.SetexCtx(ctx, CacheKey(hash), val, secs); err != nil {
		logc.Errorw(ctx, "api key auth cache write failed", logc.Field("error", err))
	}
}

// loadPG reads the key, its project and its organization from PostgreSQL. A
// missing row (unknown key, hard-deleted parent) yields a negative entry; any
// other error is returned so the caller fails closed with 503.
func (a *Authenticator) loadPG(ctx context.Context, hash string) (CacheEntry, error) {
	if a.db == nil {
		return CacheEntry{}, errors.New("auth: nil database")
	}
	var (
		keyID, projectID, orgID                string
		keyStatus, projectStatus, orgStatus    string
		expiresAt, keyDeleted, projDel, orgDel sql.NullTime
	)
	err := a.db.QueryRowContext(ctx, `
		SELECT k.key_id, k.project_id, k.org_id, k.status, k.expires_at, k.deleted_at,
		       p.status, p.deleted_at, o.status, o.deleted_at
		FROM api_keys k
		JOIN projects p ON p.id = k.project_id AND p.org_id = k.org_id
		JOIN organizations o ON o.id = k.org_id
		WHERE k.key_hash = $1`, hash).
		Scan(&keyID, &projectID, &orgID, &keyStatus, &expiresAt, &keyDeleted,
			&projectStatus, &projDel, &orgStatus, &orgDel)
	if errors.Is(err, sql.ErrNoRows) {
		return CacheEntry{NotFound: true}, nil
	}
	if err != nil {
		return CacheEntry{}, err
	}
	if keyDeleted.Valid {
		return CacheEntry{NotFound: true}, nil
	}
	entry := CacheEntry{
		KeyID:         keyID,
		ProjectID:     projectID,
		OrgID:         orgID,
		Status:        keyStatus,
		ProjectStatus: projectStatus,
		OrgStatus:     orgStatus,
	}
	if expiresAt.Valid {
		t := expiresAt.Time.UTC()
		entry.ExpiresAt = &t
	}
	if projDel.Valid {
		entry.ProjectStatus = "deleted"
	}
	if orgDel.Valid {
		entry.OrgStatus = "deleted"
	}
	return entry, nil
}

// touchLastUsed updates api_keys.last_used_at best-effort without delaying the
// request.
func (a *Authenticator) touchLastUsed(ctx context.Context, keyID string) {
	if a.db == nil || keyID == "" {
		return
	}
	go func() {
		uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		if _, err := a.db.ExecContext(uctx, `UPDATE api_keys SET last_used_at = now() WHERE key_id = $1`, keyID); err != nil {
			logc.Errorw(uctx, "update api_keys.last_used_at failed", logc.Field("error", err))
		}
	}()
}

// decide applies the auth decision order (docs/api/v1-contract.md §5.2,
// testing-strategy T-AUTH-02): key state, expiry, project state, org state.
func decide(e CacheEntry, now time.Time) (Principal, *apperror.Error) {
	p := Principal{KeyID: e.KeyID, ProjectID: e.ProjectID, OrgID: e.OrgID}
	switch {
	case e.NotFound || e.KeyID == "":
		return Principal{}, apperror.NewV1("invalid_api_key", "")
	case e.Status == "revoked":
		return Principal{}, apperror.NewV1("api_key_revoked", "")
	case e.Status == "disabled":
		return Principal{}, apperror.NewV1("api_key_disabled", "")
	case e.ExpiresAt != nil && !e.ExpiresAt.After(now):
		return Principal{}, apperror.NewV1("api_key_expired", "")
	case e.ProjectStatus == "archived" || e.ProjectStatus == "deleted":
		return Principal{}, apperror.NewV1("project_archived", "")
	case e.OrgStatus == "suspended":
		return Principal{}, apperror.NewV1("organization_suspended", "")
	case e.OrgStatus == "deleted":
		return Principal{}, apperror.NewV1("invalid_api_key", "")
	}
	return p, nil
}
