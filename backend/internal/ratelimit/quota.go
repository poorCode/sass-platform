package ratelimit

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/zeromicro/go-zero/core/logc"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// QuotaCachePrefix is the Redis key prefix for the effective-quota cache
// (quota:cfg:<project_id>). The cache entry is a Redis hash with fields
// rpm/tpm/concurrency/monthly_token_quota and the TTL cfg.QuotaCacheTTL;
// InvalidateQuota deletes it on quota changes so they take effect immediately
// for new requests (T-QL-08, docs/data/quota-and-rate-limit.md §7).
const QuotaCachePrefix = "quota:cfg:"

// QuotaCacheKey is quota:cfg:<project_id>.
func QuotaCacheKey(projectID string) string { return QuotaCachePrefix + projectID }

// PGQuotaSource reads the per-project quota from PostgreSQL (the quotas table;
// projects without a row inherit the default quota) and caches the effective
// value in Redis for cfg.QuotaCacheTTL. PG is authoritative: the cache only
// saves round trips, and a Redis failure falls back to PG.
type PGQuotaSource struct {
	db       *sql.DB
	rds      *redis.Redis
	defaultQ Quota
	cacheTTL time.Duration
}

// NewPGQuotaSource returns a PostgreSQL-backed QuotaSource. A nil rds disables
// the Redis cache.
func NewPGQuotaSource(db *sql.DB, rds *redis.Redis, defaultQuota Quota, cacheTTL time.Duration) *PGQuotaSource {
	if cacheTTL <= 0 {
		cacheTTL = 10 * time.Second
	}
	return &PGQuotaSource{db: db, rds: rds, defaultQ: defaultQuota, cacheTTL: cacheTTL}
}

// Quota implements QuotaSource. It checks the Redis cache first, then loads
// from PG and refreshes the cache. A missing quotas row yields the default
// quota.
func (s *PGQuotaSource) Quota(ctx context.Context, projectID string) (Quota, error) {
	if s.rds != nil {
		if q, ok := s.readCache(ctx, projectID); ok {
			return q, nil
		}
	}
	q, found, err := s.loadPG(ctx, projectID)
	if err != nil {
		return Quota{}, err
	}
	if !found {
		q = s.defaultQ
	}
	if s.rds != nil {
		s.writeCache(ctx, projectID, q)
	}
	return q, nil
}

func (s *PGQuotaSource) loadPG(ctx context.Context, projectID string) (Quota, bool, error) {
	if s.db == nil {
		return Quota{}, false, errors.New("ratelimit: nil database")
	}
	var q Quota
	err := s.db.QueryRowContext(ctx,
		`SELECT rpm, tpm, concurrency, monthly_token_quota FROM quotas WHERE project_id = $1`,
		projectID,
	).Scan(&q.RPM, &q.TPM, &q.Concurrency, &q.MonthlyTokenQuota)
	if errors.Is(err, sql.ErrNoRows) {
		return Quota{}, false, nil
	}
	if err != nil {
		return Quota{}, false, fmt.Errorf("query quotas: %w", err)
	}
	return q, true, nil
}

// readCache reads the cached quota hash. Values are parsed defensively: a
// malformed cache entry is ignored and overwritten from PG.
func (s *PGQuotaSource) readCache(ctx context.Context, projectID string) (Quota, bool) {
	vals, err := s.rds.HgetallCtx(ctx, QuotaCacheKey(projectID))
	if err != nil || len(vals) == 0 {
		return Quota{}, false
	}
	rpm, ok1 := toInt64(vals["rpm"])
	tpm, ok2 := toInt64(vals["tpm"])
	conc, ok3 := toInt64(vals["concurrency"])
	monthly, ok4 := toInt64(vals["monthly_token_quota"])
	if !ok1 || !ok2 || !ok3 || !ok4 {
		return Quota{}, false
	}
	return Quota{RPM: int(rpm), TPM: tpm, Concurrency: int(conc), MonthlyTokenQuota: monthly}, true
}

func (s *PGQuotaSource) writeCache(ctx context.Context, projectID string, q Quota) {
	key := QuotaCacheKey(projectID)
	ttl := s.cacheTTL.Milliseconds()
	args := []any{
		"HSET", key,
		"rpm", q.RPM,
		"tpm", q.TPM,
		"concurrency", q.Concurrency,
		"monthly_token_quota", q.MonthlyTokenQuota,
	}
	_, _ = s.rds.DoCtx(ctx, args...)
	_, _ = s.rds.DoCtx(ctx, "PEXPIRE", key, ttl)
}

// InvalidateQuota deletes the cached quota for projectID so the next decision
// reads the updated quota from PG (called by PATCH /ops/api/projects/:id/quota
// after the DB commit; docs/architecture/ops-console.md §4.5; T-QL-08, T-OPS-05).
// If rds is nil the call is a no-op.
func InvalidateQuota(ctx context.Context, rds *redis.Redis, projectID string) error {
	if rds == nil {
		return nil
	}
	if _, err := rds.DelCtx(ctx, QuotaCacheKey(projectID)); err != nil {
		logc.Errorw(ctx, "invalidate quota cache failed",
			logc.Field("project_id", projectID),
			logc.Field("error", err))
		return err
	}
	return nil
}

// CatalogVersionKey is the Redis key bumped after any catalog, price or quota
// write so the gateway refreshes its snapshot within 1s (ADR-0012).
const CatalogVersionKey = "catalog:version"

// BumpCatalogVersion atomically increments catalog:version and returns the new
// value. Call it after committing catalog/price/quota changes (with
// InvalidateQuota for quota changes) so the gateway snapshot and quota cache
// refresh immediately (docs/architecture/ops-console.md §4.5; T-OPS-05).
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
