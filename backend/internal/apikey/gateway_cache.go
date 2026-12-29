package apikey

import (
	"context"
	"database/sql"

	"github.com/poorCode/sass-platform/backend/internal/tenant"
	"github.com/zeromicro/go-zero/core/logx"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// PersonalQuotaCachePrefix is the Redis key prefix for the effective personal
// quota config cache (quota:personal:cfg:<org_id>:<user_id>; ADR-0023,
// docs/data/quota-and-rate-limit.md §1/§7). The gateway reads it on the
// request hot path with a short TTL and falls back to PostgreSQL; the control
// plane deletes the key after a quota write so changes take effect
// immediately.
const PersonalQuotaCachePrefix = "quota:personal:cfg:"

// PersonalQuotaCacheKey is quota:personal:cfg:<org_id>:<user_id>.
func PersonalQuotaCacheKey(orgID, userID string) string {
	return PersonalQuotaCachePrefix + orgID + ":" + userID
}

// GatewayCache evicts the gateway's Redis read caches after a control-plane or
// ops write commits: the API-key auth cache `apikey:auth:<sha256>` (Project
// and Personal API Keys, ADR-0003) and the personal quota config cache
// `quota:personal:cfg:<org_id>:<user_id>` (ADR-0023, ADR-0024). It is the
// single owner of those key families, the hash collection queries and the
// "after commit, best-effort, TTL bounds staleness" policy.
//
// Every method is a no-op when its dependencies are nil or the ids are empty,
// and logs (never returns) deletion failures: the business change is already
// committed and the 60s / 10s TTLs bound staleness. Callers invoke the method
// for the entity that changed after the transaction commits.
type GatewayCache struct {
	db  *sql.DB
	rds *redis.Redis
}

// NewGatewayCache returns a GatewayCache backed by db and rds. Either may be
// nil: a nil Redis client disables eviction, and a nil database makes the
// hash-collection methods no-ops (InvalidateKeys and InvalidatePersonalQuota
// only need Redis).
func NewGatewayCache(db *sql.DB, rds *redis.Redis) *GatewayCache {
	return &GatewayCache{db: db, rds: rds}
}

// InvalidateKeys deletes the gateway auth-cache entries for the given key
// hashes (create/disable/enable/rotate/revoke/delete). Empty hashes are
// skipped; a nil Redis client is a no-op.
func (c *GatewayCache) InvalidateKeys(ctx context.Context, hashes ...string) {
	if c == nil || c.rds == nil || len(hashes) == 0 {
		return
	}
	keys := make([]string, 0, len(hashes))
	for _, h := range hashes {
		if h == "" {
			continue
		}
		keys = append(keys, AuthCacheKey(h))
	}
	if len(keys) == 0 {
		return
	}
	if _, err := c.rds.DelCtx(ctx, keys...); err != nil {
		logx.WithContext(ctx).Errorf("apikey: invalidate auth cache: %v", err)
	}
}

// InvalidateMember deletes the gateway auth-cache entries of every Personal
// API Key of userID in scope's Organization (membership removal / leave /
// re-accept). The query is tenant-scoped (ADR-0001).
func (c *GatewayCache) InvalidateMember(ctx context.Context, scope tenant.Scope, userID string) {
	if c == nil || c.db == nil || c.rds == nil || userID == "" {
		return
	}
	hashes, err := queryHashRows(tenant.NewScoped(c.db, scope).Query(ctx,
		`SELECT key_hash FROM personal_api_keys WHERE org_id = $1 AND user_id = $2`, userID))
	if err != nil {
		logx.WithContext(ctx).Errorf("apikey: list personal key hashes for cache invalidation: %v", err)
		return
	}
	c.InvalidateKeys(ctx, hashes...)
}

// InvalidateProject deletes the gateway auth-cache entries of every API Key
// and bound Personal API Key of projectID in scope (project archive /
// unarchive / delete). The queries are tenant-scoped (ADR-0001).
func (c *GatewayCache) InvalidateProject(ctx context.Context, scope tenant.Scope, projectID string) {
	if c == nil || c.db == nil || c.rds == nil || projectID == "" {
		return
	}
	scoped := tenant.NewScoped(c.db, scope)
	keyHashes, err := queryHashRows(scoped.Query(ctx,
		`SELECT key_hash FROM api_keys WHERE org_id = $1 AND project_id = $2`, projectID))
	if err != nil {
		logx.WithContext(ctx).Errorf("apikey: list project key hashes for cache invalidation: %v", err)
	} else {
		c.InvalidateKeys(ctx, keyHashes...)
	}
	personalHashes, err := queryHashRows(scoped.Query(ctx,
		`SELECT key_hash FROM personal_api_keys WHERE org_id = $1 AND project_id = $2`, projectID))
	if err != nil {
		logx.WithContext(ctx).Errorf("apikey: list project personal key hashes for cache invalidation: %v", err)
		return
	}
	c.InvalidateKeys(ctx, personalHashes...)
}

// InvalidateOrg deletes the gateway auth-cache entries of every API Key and
// Personal API Key of orgID (Organization suspend / resume). The queries are
// tenant-scoped (ADR-0001).
func (c *GatewayCache) InvalidateOrg(ctx context.Context, orgID string) {
	if c == nil || c.db == nil || c.rds == nil || orgID == "" {
		return
	}
	scope, err := tenant.NewScope(orgID)
	if err != nil {
		logx.WithContext(ctx).Errorf("apikey: invalid org cache scope: %v", err)
		return
	}
	scoped := tenant.NewScoped(c.db, scope)
	keyHashes, err := queryHashRows(scoped.Query(ctx,
		`SELECT key_hash FROM api_keys WHERE org_id = $1`))
	if err != nil {
		logx.WithContext(ctx).Errorf("apikey: list org key hashes for cache invalidation: %v", err)
	} else {
		c.InvalidateKeys(ctx, keyHashes...)
	}
	personalHashes, err := queryHashRows(scoped.Query(ctx,
		`SELECT key_hash FROM personal_api_keys WHERE org_id = $1`))
	if err != nil {
		logx.WithContext(ctx).Errorf("apikey: list org personal key hashes for cache invalidation: %v", err)
		return
	}
	c.InvalidateKeys(ctx, personalHashes...)
}

// InvalidateUser deletes the gateway auth-cache entries of every Personal API
// Key of userID across all Organizations (ops user disable / enable). There
// is no single tenant scope for a cross-org user, so the query is by user_id
// (ADR-0020 restricted exception).
func (c *GatewayCache) InvalidateUser(ctx context.Context, userID string) {
	if c == nil || c.db == nil || c.rds == nil || userID == "" {
		return
	}
	hashes, err := queryHashRows(c.db.QueryContext(ctx,
		`SELECT key_hash FROM personal_api_keys WHERE user_id = $1`, userID))
	if err != nil {
		logx.WithContext(ctx).Errorf("apikey: list user personal key hashes for cache invalidation: %v", err)
		return
	}
	c.InvalidateKeys(ctx, hashes...)
}

// InvalidatePersonalQuota deletes the cached personal quota config for
// (orgID, userID) so the next gateway request reads the updated quota from PG
// (PATCH /members/:id/personal-quota and Quota Request approval, after the DB
// commit). A nil Redis client or empty id is a no-op.
func (c *GatewayCache) InvalidatePersonalQuota(ctx context.Context, orgID, userID string) {
	if c == nil || c.rds == nil || orgID == "" || userID == "" {
		return
	}
	if _, err := c.rds.DelCtx(ctx, PersonalQuotaCacheKey(orgID, userID)); err != nil {
		logx.WithContext(ctx).Errorf("apikey: invalidate personal quota cache failed: %v", err)
	}
}

func queryHashRows(rows *sql.Rows, err error) ([]string, error) {
	if err != nil {
		return nil, err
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
	return hashes, nil
}
