// Package auth implements the gateway API-key authentication step
// (docs/architecture/data-plane-gateway.md §2, docs/operations/testing-strategy.md
// T-AUTH-02 / T-AUTH-03 / T-PQ-01): `Authorization: Bearer sk-...` validated
// against a single Redis GET of `apikey:auth:<sha256>`, falling back to
// PostgreSQL when the cache misses or Redis fails (fail-closed: PG is
// authoritative; PG failures yield 503).
//
// Both Project API Keys (api_keys) and Personal API Keys (personal_api_keys,
// ADR-0023) are recognised on the same single-GET path. A personal key's
// owning Membership and User status are loaded into the cache entry and
// evaluated on every read: active is allowed, key revoked -> 401
// api_key_revoked, any other status -> 401 invalid_api_key (personal keys
// have no disabled state and no expiry: active -> revoked terminal only),
// Membership removed / User disabled -> 401 invalid_api_key (recover on
// re-add / re-enable without changing the key row), bound Project archived ->
// 403 project_archived, Org suspended -> 403 organization_suspended. Project
// API Keys keep their full active <-> disabled / revoked + expires_at
// lifecycle and error codes.
//
// The key hash, cache key and cache entry format are the canonical shared
// convention in internal/apikey (ADR-0003): the positive value is
// apikey.EncodeAuthCacheEntry(AuthCacheEntry) with TTL AuthCachePositiveTTL
// (60s), the negative value is the AuthCacheNegativeValue sentinel ("!not_found")
// with TTL AuthCacheNegativeTTL (5s). Decisions (revoked, disabled, expired,
// membership/user status, archived project, suspended org) are evaluated on
// every read against the current clock, so a cached project-key entry
// respects key expiry (personal keys carry no expiry / disabled state).
// Control-plane/ops writers delete the cache key via
// apikey.InvalidateAuthCache in the same request that commits a key, project,
// org, membership or user state change.
package auth

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/apikey"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/zeromicro/go-zero/core/logc"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// Principal is the authenticated API-key identity carried through the request
// pipeline. Personal API Keys (ADR-0023) carry the owning UserID and
// Personal=true; Project API Keys leave both empty/false.
type Principal struct {
	KeyID     string
	ProjectID string
	OrgID     string
	UserID    string
	Personal  bool
}

// Config configures the auth cache TTLs (T-AUTH-03). Zero values use the
// canonical apikey.AuthCachePositiveTTL / apikey.AuthCacheNegativeTTL.
type Config struct {
	// CacheTTL is the positive cache TTL (default 60s).
	CacheTTL time.Duration
	// NegativeTTL is the negative cache TTL (default 5s).
	NegativeTTL time.Duration
	// FallbackHook, when set, is called every time an auth request misses or
	// cannot read the Redis cache and falls back to PostgreSQL
	// (gateway_auth_redis_fallbacks_total, observability.md §3.1).
	FallbackHook func()
}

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
		cfg.CacheTTL = apikey.AuthCachePositiveTTL
	}
	if cfg.NegativeTTL <= 0 {
		cfg.NegativeTTL = apikey.AuthCacheNegativeTTL
	}
	if clk == nil {
		clk = clock.System{}
	}
	return &Authenticator{db: db, rds: rds, cfg: cfg, clk: clk}
}

// Authenticate validates the Authorization header value ("Bearer sk-...").
// It returns either the authenticated Principal or a platform /v1 error:
// 401 missing_api_key / invalid_api_key / api_key_revoked / api_key_disabled /
// api_key_expired (project keys only), 403 project_archived /
// organization_suspended, or
// 503 service_unavailable when the cache misses and PG is unreachable
// (fail-closed).
func (a *Authenticator) Authenticate(ctx context.Context, authHeader string) (Principal, *apperror.Error) {
	tok, ok := parseBearer(authHeader)
	if !ok {
		return Principal{}, apperror.NewV1("missing_api_key", "")
	}
	if !strings.HasPrefix(tok, apikey.Prefix) {
		return Principal{}, apperror.NewV1("invalid_api_key", "")
	}
	hash := apikey.Hash(tok)

	if entry, negative, hit := a.readCache(ctx, hash); hit {
		if negative {
			return Principal{}, apperror.NewV1("invalid_api_key", "")
		}
		return decide(entry, a.clk.Now())
	}

	if a.cfg.FallbackHook != nil {
		a.cfg.FallbackHook()
	}
	entry, negative, err := a.loadPG(ctx, hash)
	if err != nil {
		logc.Errorw(ctx, "api key lookup failed", logc.Field("error", err))
		return Principal{}, apperror.NewV1("service_unavailable", "")
	}
	a.writeCache(ctx, hash, entry, negative)
	if !negative {
		a.touchLastUsed(ctx, entry)
	}
	if negative {
		return Principal{}, apperror.NewV1("invalid_api_key", "")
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

// validCacheEntry reports whether a decoded positive cache entry can be
// trusted: it must carry a key id and a known key status. Anything else is
// treated as a cache miss and refetched from PG. A personal entry must also
// carry its owning user id and the membership/user statuses the decision needs.
func validCacheEntry(e apikey.AuthCacheEntry) bool {
	if e.KeyID == "" {
		return false
	}
	if e.IsPersonal() {
		// Personal keys are active -> revoked only; entries carry their
		// owning user and membership/user statuses needed by the decision.
		if e.UserID == "" || e.MembershipStatus == "" || e.UserStatus == "" {
			return false
		}
		switch e.KeyStatus {
		case "active", "revoked":
			return true
		default:
			return false
		}
	}
	switch e.KeyStatus {
	case "active", "disabled", "revoked":
		return true
	default:
		return false
	}
}

// readCache performs the single Redis GET on apikey.AuthCacheKey(hash). It
// returns (entry, false, true) for a positive hit, (zero, true, true) for a
// negative-cache hit, and hit=false for a miss, a malformed/untrusted value or
// a Redis error so the caller falls back to PG.
func (a *Authenticator) readCache(ctx context.Context, hash string) (apikey.AuthCacheEntry, bool, bool) {
	if a.rds == nil {
		return apikey.AuthCacheEntry{}, false, false
	}
	raw, err := a.rds.GetCtx(ctx, apikey.AuthCacheKey(hash))
	if err != nil {
		logc.Errorw(ctx, "api key auth cache read failed", logc.Field("error", err))
		return apikey.AuthCacheEntry{}, false, false
	}
	if raw == "" {
		return apikey.AuthCacheEntry{}, false, false
	}
	if raw == apikey.AuthCacheNegativeValue {
		return apikey.AuthCacheEntry{}, true, true
	}
	entry, found, err := apikey.DecodeAuthCacheEntry(raw)
	if err != nil || !found {
		// Malformed or unexpected cache value: treat as a miss and refill
		// from PG. The new value overwrites the bad one.
		return apikey.AuthCacheEntry{}, false, false
	}
	if !validCacheEntry(entry) {
		return apikey.AuthCacheEntry{}, false, false
	}
	return entry, false, true
}

// writeCache stores the canonical cache value in Redis with the positive or
// negative TTL. Write failures are ignored (the cache is an optimisation over
// authoritative PG).
func (a *Authenticator) writeCache(ctx context.Context, hash string, entry apikey.AuthCacheEntry, negative bool) {
	if a.rds == nil {
		return
	}
	key := apikey.AuthCacheKey(hash)
	var (
		val string
		ttl time.Duration
	)
	if negative {
		val, ttl = apikey.AuthCacheNegativeValue, a.cfg.NegativeTTL
	} else {
		val, ttl = apikey.EncodeAuthCacheEntry(entry), a.cfg.CacheTTL
	}
	secs := int(ttl / time.Second)
	if secs < 1 {
		secs = 1
	}
	if err := a.rds.SetexCtx(ctx, key, val, secs); err != nil {
		logc.Errorw(ctx, "api key auth cache write failed", logc.Field("error", err))
	}
}

// loadPG reads the key, its project and its organization from PostgreSQL. A
// Project API Key is looked up in api_keys first; when that misses, the hash
// is looked up in personal_api_keys together with the owning Membership and
// User row (ADR-0023, data-plane-gateway §2). A missing row (unknown key,
// hard-deleted parent) yields negative=true; any other error is returned so
// the caller fails closed with 503.
func (a *Authenticator) loadPG(ctx context.Context, hash string) (apikey.AuthCacheEntry, bool, error) {
	if a.db == nil {
		return apikey.AuthCacheEntry{}, false, errors.New("auth: nil database")
	}
	entry, negative, err := a.loadProjectKeyPG(ctx, hash)
	if err != nil || !negative {
		return entry, negative, err
	}
	return a.loadPersonalKeyPG(ctx, hash)
}

// loadProjectKeyPG loads a Project API Key row (api_keys join projects join
// organizations). Missing/soft-deleted rows yield negative=true.
func (a *Authenticator) loadProjectKeyPG(ctx context.Context, hash string) (apikey.AuthCacheEntry, bool, error) {
	var (
		keyID, projectID, orgID                string
		last4                                  string
		keyStatus, projectStatus, orgStatus    string
		expiresAt, keyDeleted, projDel, orgDel sql.NullTime
	)
	err := a.db.QueryRowContext(ctx, `
		SELECT k.key_id, k.project_id, k.org_id, k.status, k.expires_at, k.deleted_at, k.last4,
		       p.status, p.deleted_at, o.status, o.deleted_at
		FROM api_keys k
		JOIN projects p ON p.id = k.project_id AND p.org_id = k.org_id
		JOIN organizations o ON o.id = k.org_id
		WHERE k.key_hash = $1`, hash).
		Scan(&keyID, &projectID, &orgID, &keyStatus, &expiresAt, &keyDeleted, &last4,
			&projectStatus, &projDel, &orgStatus, &orgDel)
	if errors.Is(err, sql.ErrNoRows) {
		return apikey.AuthCacheEntry{}, true, nil
	}
	if err != nil {
		return apikey.AuthCacheEntry{}, false, err
	}
	if keyDeleted.Valid {
		return apikey.AuthCacheEntry{}, true, nil
	}
	entry := apikey.AuthCacheEntry{
		KeyID:         keyID,
		KeyKind:       apikey.KeyKindProject,
		OrgID:         orgID,
		ProjectID:     projectID,
		KeyStatus:     keyStatus,
		ProjectStatus: projectStatus,
		OrgStatus:     orgStatus,
		Last4:         last4,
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
	return entry, false, nil
}

// loadPersonalKeyPG loads a Personal API Key row together with its bound
// Project, owning Membership/User status and Organization status. The
// personal key is not tied to a Project membership row: the membership is
// keyed by (org_id, user_id). A missing row yields negative=true; the status
// decision happens in decide (key state -> membership/user -> project -> org).
func (a *Authenticator) loadPersonalKeyPG(ctx context.Context, hash string) (apikey.AuthCacheEntry, bool, error) {
	var (
		keyID, userID, projectID, orgID     string
		last4                               string
		keyStatus, projectStatus, orgStatus string
		membershipStatus, userStatus        string
		projDel, orgDel, memDel, userDel    sql.NullTime
	)
	err := a.db.QueryRowContext(ctx, `
		SELECT k.key_id, k.user_id, k.project_id, k.org_id, k.status, k.last4,
		       p.status, p.deleted_at, o.status, o.deleted_at,
		       m.status, m.deleted_at, u.status, u.deleted_at
		FROM personal_api_keys k
		JOIN projects p ON p.id = k.project_id AND p.org_id = k.org_id
		JOIN organizations o ON o.id = k.org_id
		JOIN memberships m ON m.org_id = k.org_id AND m.user_id = k.user_id
		JOIN users u ON u.user_id = k.user_id
		WHERE k.key_hash = $1`, hash).
		Scan(&keyID, &userID, &projectID, &orgID, &keyStatus, &last4,
			&projectStatus, &projDel, &orgStatus, &orgDel,
			&membershipStatus, &memDel, &userStatus, &userDel)
	if errors.Is(err, sql.ErrNoRows) {
		return apikey.AuthCacheEntry{}, true, nil
	}
	if err != nil {
		return apikey.AuthCacheEntry{}, false, err
	}
	entry := apikey.AuthCacheEntry{
		KeyID:            keyID,
		KeyKind:          apikey.KeyKindPersonal,
		OrgID:            orgID,
		ProjectID:        projectID,
		UserID:           userID,
		KeyStatus:        keyStatus,
		ProjectStatus:    projectStatus,
		OrgStatus:        orgStatus,
		MembershipStatus: membershipStatus,
		UserStatus:       userStatus,
		Last4:            last4,
	}
	// Personal keys have no expiry (active -> revoked terminal only): never
	// populate ExpiresAt for a personal entry.
	if projDel.Valid {
		entry.ProjectStatus = "deleted"
	}
	if orgDel.Valid {
		entry.OrgStatus = "deleted"
	}
	if memDel.Valid {
		entry.MembershipStatus = "removed"
	}
	if userDel.Valid {
		entry.UserStatus = "disabled"
	}
	return entry, false, nil
}

// touchLastUsed updates api_keys.last_used_at (or personal_api_keys for a
// personal key) best-effort without delaying the request.
func (a *Authenticator) touchLastUsed(ctx context.Context, entry apikey.AuthCacheEntry) {
	if a.db == nil || entry.KeyID == "" {
		return
	}
	query := `UPDATE api_keys SET last_used_at = now() WHERE key_id = $1`
	if entry.IsPersonal() {
		query = `UPDATE personal_api_keys SET last_used_at = now() WHERE key_id = $1`
	}
	go func() {
		uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		if _, err := a.db.ExecContext(uctx, query, entry.KeyID); err != nil {
			logc.Errorw(uctx, "update api key last_used_at failed", logc.Field("error", err))
		}
	}()
}

// decide applies the auth decision order (docs/api/v1-contract.md §5.2,
// testing-strategy T-AUTH-02, T-PQ-01): key state, expiry (project keys only),
// then for personal keys membership/user state, then project state, org state.
// (Project keys have no membership/user dimension.)
func decide(e apikey.AuthCacheEntry, now time.Time) (Principal, *apperror.Error) {
	p := Principal{KeyID: e.KeyID, ProjectID: e.ProjectID, OrgID: e.OrgID, UserID: e.UserID, Personal: e.IsPersonal()}
	if e.KeyID == "" {
		return Principal{}, apperror.NewV1("invalid_api_key", "")
	}
	if e.IsPersonal() {
		// Personal API Keys are active -> revoked (terminal) only: no disabled
		// state and no expiry (GLOSSARY.md Personal API Key lifecycle).
		switch e.KeyStatus {
		case "active":
		case "revoked":
			return Principal{}, apperror.NewV1("api_key_revoked", "")
		default:
			return Principal{}, apperror.NewV1("invalid_api_key", "")
		}
		// Membership removal/leave or user disable fails auth without changing
		// the key status (ADR-0023): re-joining or re-enabling restores it.
		if e.MembershipStatus != "active" || e.UserStatus != "active" {
			return Principal{}, apperror.NewV1("invalid_api_key", "")
		}
	} else {
		switch {
		case e.KeyStatus == "revoked":
			return Principal{}, apperror.NewV1("api_key_revoked", "")
		case e.KeyStatus == "disabled":
			return Principal{}, apperror.NewV1("api_key_disabled", "")
		case e.KeyStatus != "active":
			return Principal{}, apperror.NewV1("invalid_api_key", "")
		case e.ExpiresAt != nil && !e.ExpiresAt.After(now):
			return Principal{}, apperror.NewV1("api_key_expired", "")
		}
	}
	switch {
	case e.ProjectStatus == "archived" || e.ProjectStatus == "deleted":
		return Principal{}, apperror.NewV1("project_archived", "")
	case e.OrgStatus == "suspended":
		return Principal{}, apperror.NewV1("organization_suspended", "")
	case e.OrgStatus == "deleted":
		return Principal{}, apperror.NewV1("invalid_api_key", "")
	}
	return p, nil
}
