package ratelimit_test

import (
	"context"
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
)

// Personal Quota config-cache helpers shared by console-api (write path
// invalidation) and the gateway (read path in PQ-06): key format
// quota:personal:cfg:<org_id>:<user_id>, and InvalidatePersonalQuota deletes
// it (nil Redis client is a no-op). Namespaced per test on the shared Redis.
func TestPersonalQuotaCacheKeyAndInvalidate(t *testing.T) {
	ctx := context.Background()
	rds := sharedRDS(t)
	suffix := ids.Real("")
	orgID := "org_rl_pq_" + suffix
	userID := "usr_rl_pq_" + suffix

	key := ratelimit.PersonalQuotaCacheKey(orgID, userID)
	wantKey := "quota:personal:cfg:" + orgID + ":" + userID
	if key != wantKey {
		t.Fatalf("PersonalQuotaCacheKey = %q, want %q", key, wantKey)
	}

	// Prime the cache entry, then invalidate it: the key is gone immediately.
	if err := rds.SetexCtx(ctx, key, "200000000", 60); err != nil {
		t.Fatal(err)
	}
	if err := ratelimit.InvalidatePersonalQuota(ctx, rds, orgID, userID); err != nil {
		t.Fatalf("InvalidatePersonalQuota: %v", err)
	}
	if exists, err := rds.ExistsCtx(ctx, key); err != nil || exists {
		t.Fatalf("cache key survived invalidation (exists=%v err=%v)", exists, err)
	}

	// Another member's key is untouched.
	otherKey := ratelimit.PersonalQuotaCacheKey(orgID, "usr_rl_pq_other_"+suffix)
	t.Cleanup(func() { _, _ = rds.DelCtx(ctx, otherKey) })
	if err := rds.SetexCtx(ctx, otherKey, "1", 60); err != nil {
		t.Fatal(err)
	}
	if err := ratelimit.InvalidatePersonalQuota(ctx, rds, orgID, userID); err != nil {
		t.Fatal(err)
	}
	if exists, err := rds.ExistsCtx(ctx, otherKey); err != nil || !exists {
		t.Fatalf("unrelated member's cache key deleted (exists=%v err=%v)", exists, err)
	}

	// A nil Redis client is a no-op.
	if err := ratelimit.InvalidatePersonalQuota(ctx, nil, orgID, userID); err != nil {
		t.Fatalf("InvalidatePersonalQuota(nil) = %v, want nil", err)
	}
}
