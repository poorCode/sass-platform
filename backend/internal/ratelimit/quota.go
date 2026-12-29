package ratelimit

import (
	"context"
	"errors"
	"fmt"

	"github.com/zeromicro/go-zero/core/stores/redis"
)

// CatalogVersionKey is the Redis key bumped after any catalog, price or quota
// write so the gateway refreshes its snapshot within 1s (ADR-0012).
const CatalogVersionKey = "catalog:version"

// BumpCatalogVersion atomically increments catalog:version and returns the new
// value. Call it after committing catalog/price/quota changes so the gateway
// snapshot refreshes immediately (docs/architecture/ops-console.md §4.5;
// T-OPS-05).
func BumpCatalogVersion(ctx context.Context, rds *redis.Redis) (int64, error) {
	if rds == nil {
		return 0, errors.New("ratelimit: nil redis")
	}
	n, err := rds.IncrCtx(ctx, CatalogVersionKey)
	if err != nil {
		return 0, fmt.Errorf("increment %s: %w", CatalogVersionKey, err)
	}
	return n, nil
}
