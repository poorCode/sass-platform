package ratelimit

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/tenant"
	"github.com/zeromicro/go-zero/core/logc"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// PersonalQuotaCachePrefix is the Redis key prefix for the effective personal
// quota config cache (quota:personal:cfg:<org_id>:<user_id>; ADR-0023,
// docs/data/quota-and-rate-limit.md §1/§7). The gateway reads it on the
// request hot path with a short TTL and falls back to PostgreSQL; console-api
// deletes the key after a quota write so changes take effect immediately.
const PersonalQuotaCachePrefix = "quota:personal:cfg:"

// DefaultPersonalQuotaMicro is the platform default personal quota: 200 pt =
// 200_000_000 micro-pt (ADR-0023; 1 pt = 1_000_000 micro-pt). Console-api and
// the gateway each configure a default; when omitted, both fall back here.
const DefaultPersonalQuotaMicro int64 = 200_000_000

// PersonalQuotaCacheKey is quota:personal:cfg:<org_id>:<user_id>.
func PersonalQuotaCacheKey(orgID, userID string) string {
	return PersonalQuotaCachePrefix + orgID + ":" + userID
}

// InvalidatePersonalQuota deletes the cached personal quota config for
// (orgID, userID) so the next gateway request reads the updated quota from PG
// (called by PATCH /members/:id/personal-quota and quota-request approval
// after the DB commit). If rds is nil the call is a no-op.
func InvalidatePersonalQuota(ctx context.Context, rds *redis.Redis, orgID, userID string) error {
	if rds == nil {
		return nil
	}
	key := PersonalQuotaCacheKey(orgID, userID)
	if _, err := rds.DelCtx(ctx, key); err != nil {
		logc.Errorw(ctx, "invalidate personal quota cache failed",
			logc.Field("org_id", orgID),
			logc.Field("user_id", userID),
			logc.Field("error", err))
		return err
	}
	return nil
}

// PersonalQuotaPrefix is quota:personal:<org_id>:<user_id>: (append yyyymm);
// the monthly usage counter of one member's Personal Quota
// (docs/data/quota-and-rate-limit.md §3). Distinct from the config cache key
// quota:personal:cfg:<org_id>:<user_id> (which has no trailing month).
func PersonalQuotaPrefix(orgID, userID string) string {
	return "quota:personal:" + orgID + ":" + userID + ":"
}

// PersonalQuotaKey is quota:personal:<org_id>:<user_id>:<yyyymm> for the UTC
// calendar month containing t (same month boundary as MonthlyQuotaKey).
func PersonalQuotaKey(orgID, userID string, t time.Time) string {
	return PersonalQuotaPrefix(orgID, userID) + t.UTC().Format("200601")
}

// PersonalQuotaSource resolves the effective monthly personal quota (in
// micro-pt) for one member. PGPersonalQuotaSource is the production
// PostgreSQL-backed implementation; a nil source makes the Limiter use
// Config.DefaultPersonalQuotaMicro.
type PersonalQuotaSource interface {
	PersonalQuota(ctx context.Context, orgID, userID string) (int64, error)
}

// PersonalQuotaSourceFunc adapts a function to PersonalQuotaSource.
type PersonalQuotaSourceFunc func(ctx context.Context, orgID, userID string) (int64, error)

// PersonalQuota implements PersonalQuotaSource.
func (f PersonalQuotaSourceFunc) PersonalQuota(ctx context.Context, orgID, userID string) (int64, error) {
	return f(ctx, orgID, userID)
}

// PGPersonalQuotaSource reads a member's effective monthly personal quota
// from PostgreSQL (personal_quotas; a missing row inherits the platform
// default, an explicit 0 forbids calls) and caches it in Redis under
// PersonalQuotaCacheKey for cfgTTL. PG is authoritative: the cache only saves
// round trips, and a Redis failure falls back to PG. Writes delete the cache
// key via InvalidatePersonalQuota so changes take effect immediately.
type PGPersonalQuotaSource struct {
	db           *sql.DB
	rds          *redis.Redis
	defaultMicro int64
	cacheTTL     time.Duration
}

// NewPGPersonalQuotaSource returns a PostgreSQL-backed PersonalQuotaSource.
// A non-positive defaultMicro falls back to DefaultPersonalQuotaMicro (200 pt);
// a non-positive cacheTTL falls back to 10s; a nil rds disables the cache.
func NewPGPersonalQuotaSource(db *sql.DB, rds *redis.Redis, defaultMicro int64, cacheTTL time.Duration) *PGPersonalQuotaSource {
	if defaultMicro <= 0 {
		defaultMicro = DefaultPersonalQuotaMicro
	}
	if cacheTTL <= 0 {
		cacheTTL = 10 * time.Second
	}
	return &PGPersonalQuotaSource{db: db, rds: rds, defaultMicro: defaultMicro, cacheTTL: cacheTTL}
}

// PersonalQuota implements PersonalQuotaSource: Redis cache first, then PG
// (missing row -> default). Redis read/write failures are ignored (PG
// authoritative); a PG failure is returned as an error.
func (s *PGPersonalQuotaSource) PersonalQuota(ctx context.Context, orgID, userID string) (int64, error) {
	if s.rds != nil {
		if v, ok := s.readCache(ctx, orgID, userID); ok {
			return v, nil
		}
	}
	if s.db == nil {
		return 0, errors.New("ratelimit: nil database")
	}
	// personal_quotas is a tenant table: read it through the tenant-scoped
	// repository (ADR-0001).
	scope, serr := tenant.NewScope(orgID)
	if serr != nil {
		return 0, fmt.Errorf("personal quota scope: %w", serr)
	}
	var monthly int64
	err := tenant.NewScoped(s.db, scope).QueryRow(ctx,
		`SELECT monthly_pt_micro FROM personal_quotas WHERE org_id = $1 AND user_id = $2`,
		userID).Scan(&monthly)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		monthly = s.defaultMicro
	case err != nil:
		return 0, fmt.Errorf("query personal_quotas: %w", err)
	}
	if monthly < 0 {
		monthly = s.defaultMicro
	}
	if s.rds != nil {
		s.writeCache(ctx, orgID, userID, monthly)
	}
	return monthly, nil
}

// readCache reads the cached monthly_pt_micro string. Malformed or missing
// entries are a cache miss; Redis errors are ignored (fall back to PG).
func (s *PGPersonalQuotaSource) readCache(ctx context.Context, orgID, userID string) (int64, bool) {
	v, err := s.rds.GetCtx(ctx, PersonalQuotaCacheKey(orgID, userID))
	if err != nil || v == "" {
		return 0, false
	}
	n, ok := toInt64(v)
	if !ok || n < 0 {
		return 0, false
	}
	return n, true
}

func (s *PGPersonalQuotaSource) writeCache(ctx context.Context, orgID, userID string, monthly int64) {
	_, _ = s.rds.DoCtx(ctx, "SET", PersonalQuotaCacheKey(orgID, userID), monthly, "PX", s.cacheTTL.Milliseconds())
}
