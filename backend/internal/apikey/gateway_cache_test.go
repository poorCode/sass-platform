package apikey_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/apikey"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/tenant"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// seedGatewayCacheFixture creates a temp DB with two orgs, projects, users and
// memberships for the GatewayCache invalidation tests (api_keys and
// personal_api_keys carry composite FKs to projects / memberships).
func seedGatewayCacheFixture(t *testing.T) *sql.DB {
	t.Helper()
	db, _ := dbtest.TempDB(t)
	stmts := []string{
		`INSERT INTO organizations (id, name, status) VALUES ('org_h', 'H', 'active'), ('org_h2', 'H2', 'active')`,
		`INSERT INTO projects (id, org_id, name, status) VALUES ('prj_h1', 'org_h', 'p1', 'active'), ('prj_h2', 'org_h', 'p2', 'active'), ('prj_h_o', 'org_h2', 'po', 'active')`,
		`INSERT INTO users (user_id, email, password_hash, status) VALUES ('usr_h1', 'h1@x.test', 'x', 'active'), ('usr_h2', 'h2@x.test', 'x', 'active'), ('usr_h3', 'h3@x.test', 'x', 'active')`,
		`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ('mem_h1', 'usr_h1', 'org_h', 'viewer', 'active'), ('mem_h2', 'usr_h2', 'org_h', 'viewer', 'active'), ('mem_h3', 'usr_h3', 'org_h', 'viewer', 'active'), ('mem_h1o', 'usr_h1', 'org_h2', 'viewer', 'active')`,
	}
	for _, q := range stmts {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("seedGatewayCacheFixture: %v", err)
		}
	}
	return db
}

// seedPersonalCacheKey inserts a personal_api_keys row for (orgID, userID)
// bound to projectID and stores its auth-cache entry in Redis. Returns the
// key hash; the cache entry is removed on test cleanup.
func seedPersonalCacheKey(t *testing.T, db *sql.DB, rds *redis.Redis, keyID, orgID, userID, projectID, status string) string {
	t.Helper()
	_, hash, last4 := apikey.Generate()
	if _, err := db.Exec(`INSERT INTO personal_api_keys (key_id, org_id, user_id, project_id, key_hash, last4, status)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`, keyID, orgID, userID, projectID, hash, last4, status); err != nil {
		t.Fatalf("seed personal_api_keys %s: %v", keyID, err)
	}
	ctx := context.Background()
	key := apikey.AuthCacheKey(hash)
	if err := rds.SetexCtx(ctx, key, "cached", 60); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = rds.DelCtx(context.Background(), key) })
	return hash
}

// seedProjectCacheKey inserts an api_keys row for (orgID, projectID) and
// stores its auth-cache entry in Redis. Returns the key hash.
func seedProjectCacheKey(t *testing.T, db *sql.DB, rds *redis.Redis, keyID, orgID, projectID, status string) string {
	t.Helper()
	_, hash, last4 := apikey.Generate()
	if _, err := db.Exec(`INSERT INTO api_keys (key_id, org_id, project_id, name, key_hash, last4, status, created_by)
		VALUES ($1, $2, $3, 'k', $4, $5, $6, 'usr_h1')`, keyID, orgID, projectID, hash, last4, status); err != nil {
		t.Fatalf("seed api_keys %s: %v", keyID, err)
	}
	ctx := context.Background()
	key := apikey.AuthCacheKey(hash)
	if err := rds.SetexCtx(ctx, key, "cached", 60); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = rds.DelCtx(context.Background(), key) })
	return hash
}

func personalCacheExists(t *testing.T, rds *redis.Redis, hash string) bool {
	t.Helper()
	ok, err := rds.ExistsCtx(context.Background(), apikey.AuthCacheKey(hash))
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

// T-AUTH-03 / ADR-0003: InvalidateKeys deletes the positive and negative
// auth-cache entries of the given hashes and is a no-op for a nil Redis
// client or an empty list.
func TestGatewayCache_InvalidateKeys(t *testing.T) {
	t.Parallel()
	rds := dbtest.Redis(t)
	ctx := context.Background()
	cache := apikey.NewGatewayCache(nil, rds)

	_, h1, _ := apikey.Generate()
	_, h2, _ := apikey.Generate()
	k1, k2 := apikey.AuthCacheKey(h1), apikey.AuthCacheKey(h2)
	if err := rds.SetexCtx(ctx, k1, "positive-cache", 60); err != nil {
		t.Fatal(err)
	}
	if err := rds.SetexCtx(ctx, k2, apikey.AuthCacheNegativeValue, 5); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = rds.DelCtx(context.Background(), k1, k2) })

	cache.InvalidateKeys(ctx, h1, h2)
	for _, k := range []string{k1, k2} {
		exists, err := rds.ExistsCtx(ctx, k)
		if err != nil {
			t.Fatal(err)
		}
		if exists {
			t.Errorf("cache key %q still exists after invalidation", k)
		}
	}

	// Nil Redis client, nil receiver, empty hashes and empty hash strings are
	// no-ops.
	apikey.NewGatewayCache(nil, nil).InvalidateKeys(ctx, h1)
	(*apikey.GatewayCache)(nil).InvalidateKeys(ctx, h1)
	cache.InvalidateKeys(ctx)
	cache.InvalidateKeys(ctx, "")
}

// T-PQ-01 / ADR-0023: the GatewayCache entity methods delete exactly the
// gateway auth-cache entries of the entity (member, project, org, user),
// including revoked rows, and leave unrelated entries alone.
func TestGatewayCache_EntityScopes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := seedGatewayCacheFixture(t)
	rds := dbtest.Redis(t)
	cache := apikey.NewGatewayCache(db, rds)

	// org_h: usr_h1 owns active + revoked personal keys; usr_h2 owns one
	// active personal key; usr_h3's personal key is bound to prj_h2.
	// org_h2: usr_h1 owns one active personal key (prj_h_o).
	// Project keys: one on prj_h1, one on prj_h2, one on prj_h_o.
	h1Active := seedPersonalCacheKey(t, db, rds, "pky_h_1a", "org_h", "usr_h1", "prj_h1", "active")
	h1Revoked := seedPersonalCacheKey(t, db, rds, "pky_h_1r", "org_h", "usr_h1", "prj_h1", "revoked")
	h2 := seedPersonalCacheKey(t, db, rds, "pky_h_2", "org_h", "usr_h2", "prj_h1", "active")
	hOtherOrg := seedPersonalCacheKey(t, db, rds, "pky_h_o", "org_h2", "usr_h1", "prj_h_o", "active")
	hPrj2 := seedPersonalCacheKey(t, db, rds, "pky_h_p2", "org_h", "usr_h3", "prj_h2", "active")
	pk1 := seedProjectCacheKey(t, db, rds, "key_h_1", "org_h", "prj_h1", "active")
	pk2 := seedProjectCacheKey(t, db, rds, "key_h_2", "org_h", "prj_h2", "active")
	pkOther := seedProjectCacheKey(t, db, rds, "key_h_o", "org_h2", "prj_h_o", "revoked")

	reprime := func() {
		for _, h := range []string{h1Active, h1Revoked, h2, hOtherOrg, hPrj2, pk1, pk2, pkOther} {
			if err := rds.SetexCtx(ctx, apikey.AuthCacheKey(h), "cached", 60); err != nil {
				t.Fatal(err)
			}
		}
	}
	alive := func(name, h string) bool {
		t.Helper()
		if personalCacheExists(t, rds, h) {
			return true
		}
		t.Errorf("%s entry was deleted", name)
		return false
	}
	gone := func(name, h string) {
		t.Helper()
		if personalCacheExists(t, rds, h) {
			t.Errorf("%s entry survived invalidation", name)
		}
	}

	scopeH, err := tenant.NewScope("org_h")
	if err != nil {
		t.Fatal(err)
	}

	// Member: only usr_h1's personal keys in org_h (active + revoked).
	reprime()
	cache.InvalidateMember(ctx, scopeH, "usr_h1")
	gone("u1 active", h1Active)
	gone("u1 revoked", h1Revoked)
	alive("u2", h2)
	alive("same user other org", hOtherOrg)
	alive("prj_h2 personal key", hPrj2)
	alive("prj_h1 project key", pk1)

	// Project: the project's api_keys and bound personal_api_keys in org_h.
	reprime()
	cache.InvalidateProject(ctx, scopeH, "prj_h1")
	gone("prj_h1 project key", pk1)
	gone("prj_h1 personal key u1", h1Active)
	gone("prj_h1 personal key u2", h2)
	alive("prj_h2 project key", pk2)
	alive("prj_h2 personal key", hPrj2)
	alive("other org project key", pkOther)
	alive("other org personal key", hOtherOrg)

	// Org: every api_key and personal_api_key of org_h, not org_h2.
	reprime()
	cache.InvalidateOrg(ctx, "org_h")
	gone("org_h project key prj_h1", pk1)
	gone("org_h project key prj_h2", pk2)
	gone("org_h personal key u1", h1Active)
	gone("org_h personal key u2", h2)
	gone("org_h personal key prj_h2", hPrj2)
	alive("org_h2 project key", pkOther)
	alive("org_h2 personal key", hOtherOrg)

	// User: the user's personal keys across every org (project keys are not
	// personal keys and stay).
	reprime()
	cache.InvalidateUser(ctx, "usr_h1")
	gone("org_h u1 personal key", h1Active)
	gone("org_h u1 revoked personal key", h1Revoked)
	gone("org_h2 u1 personal key", hOtherOrg)
	alive("u2 personal key", h2)
	alive("project key", pk1)

	// No-ops: nil DB / nil Redis / empty ids delete nothing.
	reprime()
	apikey.NewGatewayCache(db, nil).InvalidateMember(ctx, scopeH, "usr_h1")
	apikey.NewGatewayCache(nil, rds).InvalidateMember(ctx, scopeH, "usr_h1")
	apikey.NewGatewayCache(db, rds).InvalidateMember(ctx, scopeH, "")
	apikey.NewGatewayCache(db, rds).InvalidateProject(ctx, scopeH, "")
	apikey.NewGatewayCache(db, rds).InvalidateOrg(ctx, "")
	apikey.NewGatewayCache(db, rds).InvalidateUser(ctx, "")
	if !personalCacheExists(t, rds, h1Active) || !personalCacheExists(t, rds, pk1) {
		t.Error("no-op invalidation deleted entries")
	}
}

// A closed database must not panic: the methods log and return.
func TestGatewayCache_DatabaseErrorDoesNotPanic(t *testing.T) {
	t.Parallel()
	rds := dbtest.Redis(t)
	db, _ := dbtest.TempDB(t)
	_ = db.Close()
	cache := apikey.NewGatewayCache(db, rds)
	scope, _ := tenant.NewScope("org_err")

	cache.InvalidateMember(context.Background(), scope, "usr_err")
	cache.InvalidateProject(context.Background(), scope, "prj_err")
	cache.InvalidateOrg(context.Background(), "org_err")
	cache.InvalidateUser(context.Background(), "usr_err")
}

// ADR-0024: InvalidatePersonalQuota deletes only the member's personal quota
// config cache key; a nil Redis client and empty ids are no-ops.
func TestGatewayCache_InvalidatePersonalQuota(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	rds := dbtest.Redis(t)
	cache := apikey.NewGatewayCache(nil, rds)

	orgID, userID := "org_gc_pq", "usr_gc_pq"
	key := apikey.PersonalQuotaCacheKey(orgID, userID)
	if key != "quota:personal:cfg:"+orgID+":"+userID {
		t.Fatalf("PersonalQuotaCacheKey = %q", key)
	}
	otherKey := apikey.PersonalQuotaCacheKey(orgID, "usr_gc_pq_other")
	if err := rds.SetexCtx(ctx, key, "200000000", 60); err != nil {
		t.Fatal(err)
	}
	if err := rds.SetexCtx(ctx, otherKey, "1", 60); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = rds.DelCtx(context.Background(), key, otherKey) })

	cache.InvalidatePersonalQuota(ctx, orgID, userID)
	if exists, err := rds.ExistsCtx(ctx, key); err != nil || exists {
		t.Fatalf("personal quota cache key survived invalidation (exists=%v err=%v)", exists, err)
	}
	if exists, err := rds.ExistsCtx(ctx, otherKey); err != nil || !exists {
		t.Fatalf("unrelated member's cache key deleted (exists=%v err=%v)", exists, err)
	}

	// No-ops: nil Redis, empty ids.
	apikey.NewGatewayCache(nil, nil).InvalidatePersonalQuota(ctx, orgID, userID)
	cache.InvalidatePersonalQuota(ctx, "", userID)
	cache.InvalidatePersonalQuota(ctx, orgID, "")
	if exists, _ := rds.ExistsCtx(ctx, otherKey); !exists {
		t.Fatal("no-op invalidation deleted the other member's key")
	}
}
