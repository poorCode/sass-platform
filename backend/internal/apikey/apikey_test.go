package apikey_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/apikey"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/tenant"
	"github.com/poorCode/sass-platform/backend/internal/token"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

var (
	keyRe  = regexp.MustCompile(`^sk-[0-9A-Za-z]{43}$`)
	hashRe = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// T-AUTH-01: API Key format is `sk-` + 43 base62 chars from crypto/rand, only
// the SHA-256 hex hash + last4 are derived for storage, and the plaintext is
// never recoverable from them.
func TestGenerate_FormatHashLast4(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{}
	for i := 0; i < 300; i++ {
		key, hash, last4 := apikey.Generate()
		if !keyRe.MatchString(key) {
			t.Fatalf("key = %q, want sk- + 43 base62 chars", key)
		}
		if seen[key] {
			t.Fatalf("duplicate key generated: %q", key)
		}
		seen[key] = true
		sum := sha256.Sum256([]byte(key))
		if want := hex.EncodeToString(sum[:]); hash != want {
			t.Fatalf("hash = %q, want SHA-256 hex %q", hash, want)
		}
		if !hashRe.MatchString(hash) {
			t.Fatalf("hash = %q, want 64 lowercase hex chars", hash)
		}
		if last4 != key[len(key)-4:] || len(last4) != 4 {
			t.Fatalf("last4 = %q, want last 4 chars of key %q", last4, key)
		}
		if strings.Contains(hash, key) || strings.Contains(last4, key) {
			t.Fatal("derived metadata contains the plaintext key")
		}
		if got := apikey.Hash(key); got != hash {
			t.Fatalf("Hash(key) = %q, want %q", got, hash)
		}
		if got := apikey.Last4(key); got != last4 {
			t.Fatalf("Last4(key) = %q, want %q", got, last4)
		}
	}
}

func TestIsValid_FormatCheck(t *testing.T) {
	t.Parallel()
	key, _, _ := apikey.Generate()
	if !apikey.IsValid(key) {
		t.Fatalf("generated key %q rejected", key)
	}
	invalid := []string{
		"", "sk-", "sk-short",
		"sk-" + strings.Repeat("!", 43),
		"sk-" + strings.Repeat("A", 42),
		"sk-" + strings.Repeat("A", 44),
		"pk-" + strings.Repeat("A", 43),
		"Bearer sk-" + strings.Repeat("A", 43),
		"sk-" + strings.Repeat("A", 42) + "\n",
		" sk-" + strings.Repeat("A", 43),
	}
	for _, k := range invalid {
		if apikey.IsValid(k) {
			t.Errorf("IsValid(%q) = true, want false", k)
		}
	}
}

func TestHash_MatchesTokenHashSecret(t *testing.T) {
	t.Parallel()
	key, _, _ := apikey.Generate()
	if apikey.Hash(key) != token.HashSecret(key) {
		t.Fatal("apikey.Hash disagrees with token.HashSecret")
	}
}

func TestAuthCacheKey_AndTTLs(t *testing.T) {
	t.Parallel()
	hash := apikey.Hash("sk-" + strings.Repeat("A", 43))
	if got, want := apikey.AuthCacheKey(hash), "apikey:auth:"+hash; got != want {
		t.Fatalf("AuthCacheKey = %q, want %q", got, want)
	}
	if apikey.AuthCachePositiveTTL != 60*time.Second {
		t.Errorf("positive TTL = %v, want 60s", apikey.AuthCachePositiveTTL)
	}
	if apikey.AuthCacheNegativeTTL != 5*time.Second {
		t.Errorf("negative TTL = %v, want 5s", apikey.AuthCacheNegativeTTL)
	}
}

func TestAuthCacheEntry_EncodeDecodeRoundTrip(t *testing.T) {
	t.Parallel()
	exp := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	entry := apikey.AuthCacheEntry{
		KeyID: "key_1", OrgID: "org_1", ProjectID: "prj_1",
		KeyStatus: "active", ProjectStatus: "active", OrgStatus: "active",
		ExpiresAt: &exp, Last4: "abcd",
	}
	raw := apikey.EncodeAuthCacheEntry(entry)
	var decoded apikey.AuthCacheEntry
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		t.Fatalf("encoded entry is not JSON: %v (%s)", err, raw)
	}
	if decoded.KeyID != "key_1" || decoded.KeyStatus != "active" || decoded.Last4 != "abcd" {
		t.Fatalf("decoded = %+v", decoded)
	}

	got, found, err := apikey.DecodeAuthCacheEntry(raw)
	if err != nil || !found || got.KeyID != "key_1" || got.ProjectID != "prj_1" ||
		got.ProjectStatus != "active" || got.OrgStatus != "active" || got.ExpiresAt == nil || !got.ExpiresAt.Equal(exp) {
		t.Fatalf("DecodeAuthCacheEntry = %+v found=%v err=%v", got, found, err)
	}

	// The negative-cache sentinel decodes as "cached not-found", distinct
	// from an empty string (cache miss).
	if _, found, err := apikey.DecodeAuthCacheEntry(apikey.AuthCacheNegativeValue); err != nil || found {
		t.Fatalf("negative value: found=%v err=%v, want found=false nil", found, err)
	}
	if apikey.AuthCacheNegativeValue == "" {
		t.Fatal("negative cache value must not be empty: empty means cache miss")
	}
	if _, _, err := apikey.DecodeAuthCacheEntry("{not json"); err == nil {
		t.Fatal("malformed cache entry must return an error")
	}
}

func TestInvalidateAuthCache_DeletesEntriesInRedis(t *testing.T) {
	t.Parallel()
	rds := dbtest.Redis(t)
	ctx := context.Background()
	suffix := strings.ToLower(ids.Real("t_"))
	h1 := apikey.Hash("sk-a-" + suffix)
	h2 := apikey.Hash("sk-b-" + suffix)
	k1, k2 := apikey.AuthCacheKey(h1), apikey.AuthCacheKey(h2)
	if err := rds.SetexCtx(ctx, k1, "positive-cache", 60); err != nil {
		t.Fatal(err)
	}
	if err := rds.SetexCtx(ctx, k2, apikey.AuthCacheNegativeValue, 5); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = rds.DelCtx(context.Background(), k1, k2) })

	if err := apikey.InvalidateAuthCache(ctx, rds, h1, h2); err != nil {
		t.Fatalf("InvalidateAuthCache: %v", err)
	}
	for _, k := range []string{k1, k2} {
		exists, err := rds.ExistsCtx(ctx, k)
		if err != nil {
			t.Fatal(err)
		}
		if exists {
			t.Errorf("cache key %q still exists after invalidation", k)
		}
	}
	// A nil Redis client is a no-op (control-plane tests may run without Redis).
	if err := apikey.InvalidateAuthCache(ctx, nil, h1); err != nil {
		t.Fatalf("InvalidateAuthCache(nil rds) = %v, want nil", err)
	}
	// No hashes -> no Redis call, no error.
	if err := apikey.InvalidateAuthCache(ctx, rds); err != nil {
		t.Fatalf("InvalidateAuthCache(no hashes) = %v, want nil", err)
	}
}

// seedPersonalCacheFixture creates a temp DB with two orgs/projects/users for
// the personal key cache invalidation tests (personal_api_keys has composite
// FKs to projects and memberships).
func seedPersonalCacheFixture(t *testing.T) *sql.DB {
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
			t.Fatalf("seedPersonalCacheFixture: %v", err)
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

func personalCacheExists(t *testing.T, rds *redis.Redis, hash string) bool {
	t.Helper()
	ok, err := rds.ExistsCtx(context.Background(), apikey.AuthCacheKey(hash))
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

// M10: the shared InvalidatePersonalKeyAuthCache helper deletes the gateway
// auth cache entries for a member in one org, all members of an org, a user
// across all orgs, or a project's bound keys, including revoked rows, and
// leaves unrelated entries alone (and is a no-op for nil args / empty ids).
func TestInvalidatePersonalKeyAuthCache_Scopes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := seedPersonalCacheFixture(t)
	rds := dbtest.Redis(t)

	// org_h/user1: active + revoked; org_h/user2: active; org_h2/user1: active;
	// org_h/user3 bound to prj_h2: active (for the project-scoped helper).
	h1Active := seedPersonalCacheKey(t, db, rds, "pky_h_1a", "org_h", "usr_h1", "prj_h1", "active")
	h1Revoked := seedPersonalCacheKey(t, db, rds, "pky_h_1r", "org_h", "usr_h1", "prj_h1", "revoked")
	h2 := seedPersonalCacheKey(t, db, rds, "pky_h_2", "org_h", "usr_h2", "prj_h1", "active")
	hOtherOrg := seedPersonalCacheKey(t, db, rds, "pky_h_o", "org_h2", "usr_h1", "prj_h_o", "active")
	hPrj2 := seedPersonalCacheKey(t, db, rds, "pky_h_p2", "org_h", "usr_h3", "prj_h2", "active")

	// (org, user): only that member's entries in that org (active + revoked).
	apikey.InvalidatePersonalKeyAuthCache(ctx, db, rds, "org_h", "usr_h1")
	for name, h := range map[string]string{"u1 active": h1Active, "u1 revoked": h1Revoked} {
		if personalCacheExists(t, rds, h) {
			t.Errorf("%s entry survived (org, user) invalidation", name)
		}
	}
	for name, h := range map[string]string{"other user": h2, "same user other org": hOtherOrg, "project key": hPrj2} {
		if !personalCacheExists(t, rds, h) {
			t.Errorf("%s entry deleted by (org, user) invalidation", name)
		}
	}

	reprime := func() {
		for _, h := range []string{h1Active, h1Revoked, h2, hOtherOrg, hPrj2} {
			if err := rds.SetexCtx(ctx, apikey.AuthCacheKey(h), "cached", 60); err != nil {
				t.Fatal(err)
			}
		}
	}

	// (org, ""): every member's keys in the org, not another org.
	reprime()
	apikey.InvalidatePersonalKeyAuthCache(ctx, db, rds, "org_h", "")
	for name, h := range map[string]string{"u1 active": h1Active, "u2": h2, "project key": hPrj2} {
		if personalCacheExists(t, rds, h) {
			t.Errorf("%s entry survived org-wide invalidation", name)
		}
	}
	if !personalCacheExists(t, rds, hOtherOrg) {
		t.Error("other org's entry deleted by org-wide invalidation")
	}

	// ("", user): the user's keys across every org.
	reprime()
	apikey.InvalidatePersonalKeyAuthCache(ctx, db, rds, "", "usr_h1")
	if personalCacheExists(t, rds, h1Active) || personalCacheExists(t, rds, hOtherOrg) {
		t.Error("user's entries survived cross-org invalidation")
	}
	if !personalCacheExists(t, rds, h2) {
		t.Error("other user's entry deleted by cross-org invalidation")
	}

	// Project-scoped: only keys bound to that project in the org.
	reprime()
	scope, err := tenant.NewScope("org_h")
	if err != nil {
		t.Fatal(err)
	}
	apikey.InvalidateProjectPersonalKeyAuthCache(ctx, db, rds, scope, "prj_h2")
	if personalCacheExists(t, rds, hPrj2) {
		t.Error("project-bound personal key survived project invalidation")
	}
	if !personalCacheExists(t, rds, h2) {
		t.Error("unrelated project's key deleted by project invalidation")
	}

	// No-ops: nil Redis, nil DB, empty org+user.
	reprime()
	apikey.InvalidatePersonalKeyAuthCache(ctx, db, nil, "org_h", "usr_h1")
	apikey.InvalidatePersonalKeyAuthCache(ctx, nil, rds, "org_h", "usr_h1")
	apikey.InvalidatePersonalKeyAuthCache(ctx, db, rds, "", "")
	apikey.InvalidateProjectPersonalKeyAuthCache(ctx, nil, rds, scope, "prj_h2")
	if !personalCacheExists(t, rds, h1Active) || !personalCacheExists(t, rds, hPrj2) {
		t.Error("no-op invalidation deleted entries")
	}
}

// A closed database must not panic: the helper logs and returns.
func TestInvalidatePersonalKeyAuthCache_DatabaseErrorLogged(t *testing.T) {
	t.Parallel()
	rds := dbtest.Redis(t)
	db, _ := dbtest.TempDB(t)
	_ = db.Close()
	apikey.InvalidatePersonalKeyAuthCache(context.Background(), db, rds, "org_err", "usr_err")
	apikey.InvalidatePersonalKeyAuthCache(context.Background(), db, rds, "", "usr_err")
	scope, _ := tenant.NewScope("org_err")
	apikey.InvalidateProjectPersonalKeyAuthCache(context.Background(), db, rds, scope, "prj_err")
}
