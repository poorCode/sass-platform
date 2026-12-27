package apikey

import (
	"context"
	"database/sql"

	"github.com/poorCode/sass-platform/backend/internal/tenant"
	"github.com/zeromicro/go-zero/core/logx"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// InvalidatePersonalKeyAuthCache deletes the gateway auth-cache entries of
// Personal API Keys (personal_api_keys) and logs any lookup/invalidation
// failure (the business change is already committed; the 60s positive TTL
// bounds staleness, ADR-0003/ADR-0023). It is the single shared helper used
// by console-api (member removal/leave, invitation re-accept) and ops-api
// (user disable/enable, org suspend/resume):
//
//   - orgID != "" and userID != "": one member's keys in that org; the query
//     runs through the tenant-scoped repository (ADR-0001);
//   - orgID != "" and userID == "": every personal key of the org (org
//     suspend/resume), tenant-scoped;
//   - orgID == "" and userID != "": every personal key of the user across all
//     organizations (ops cross-org user disable/enable; there is no single
//     tenant scope for a cross-org user, so the query is by user_id);
//   - both empty: no-op.
//
// Revoked rows are included so neither a stale positive nor a negative cache
// entry survives. A nil Redis client or database is a no-op.
func InvalidatePersonalKeyAuthCache(ctx context.Context, db *sql.DB, rds *redis.Redis, orgID, userID string) {
	if rds == nil || db == nil || (orgID == "" && userID == "") {
		return
	}
	var (
		hashes []string
		err    error
	)
	switch {
	case orgID != "":
		scope, serr := tenant.NewScope(orgID)
		if serr != nil {
			logx.WithContext(ctx).Errorf("apikey: invalid personal key cache scope: %v", serr)
			return
		}
		scoped := tenant.NewScoped(db, scope)
		if userID != "" {
			hashes, err = queryPersonalKeyHashes(scoped.Query(ctx,
				`SELECT key_hash FROM personal_api_keys WHERE org_id = $1 AND user_id = $2`, userID))
		} else {
			hashes, err = queryPersonalKeyHashes(scoped.Query(ctx,
				`SELECT key_hash FROM personal_api_keys WHERE org_id = $1`))
		}
	default:
		hashes, err = queryPersonalKeyHashes(db.QueryContext(ctx,
			`SELECT key_hash FROM personal_api_keys WHERE user_id = $1`, userID))
	}
	if err != nil {
		logx.WithContext(ctx).Errorf("apikey: list personal key hashes for cache invalidation: %v", err)
		return
	}
	if err := InvalidateAuthCache(ctx, rds, hashes...); err != nil {
		logx.WithContext(ctx).Errorf("apikey: invalidate personal key auth cache: %v", err)
	}
}

// InvalidateProjectPersonalKeyAuthCache deletes the gateway auth-cache entries
// of every Personal API Key bound to projectID in scope (including revoked
// rows). Used alongside the project-key invalidation when a project is
// archived, restored or deleted. Errors are logged.
func InvalidateProjectPersonalKeyAuthCache(ctx context.Context, db *sql.DB, rds *redis.Redis, scope tenant.Scope, projectID string) {
	if rds == nil || db == nil || projectID == "" {
		return
	}
	hashes, err := queryPersonalKeyHashes(tenant.NewScoped(db, scope).Query(ctx,
		`SELECT key_hash FROM personal_api_keys WHERE org_id = $1 AND project_id = $2`, projectID))
	if err != nil {
		logx.WithContext(ctx).Errorf("apikey: list project personal key hashes for cache invalidation: %v", err)
		return
	}
	if err := InvalidateAuthCache(ctx, rds, hashes...); err != nil {
		logx.WithContext(ctx).Errorf("apikey: invalidate project personal key auth cache: %v", err)
	}
}

func queryPersonalKeyHashes(rows *sql.Rows, err error) ([]string, error) {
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
