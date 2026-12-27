package ratelimit

import (
	"context"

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
