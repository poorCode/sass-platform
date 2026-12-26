package auth_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/gateway/internal/auth"
	"github.com/poorCode/sass-platform/backend/internal/apikey"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

type fixture struct {
	t       *testing.T
	db      *sql.DB
	rds     *redis.Redis
	orgID   string
	projID  string
	keyID   string
	key     string
	keyHash string
	clk     *clock.Fake
	// auth uses the shared test Redis; authNoRedis has the cache disabled.
	auth        *auth.Authenticator
	authNoRedis *auth.Authenticator
}

// newFixture creates an isolated temp database with an active org, project
// and API key, and an Authenticator pointing at the shared test Redis.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	db, _ := dbtest.TempDB(t)
	rds := redis.MustNewRedis(redis.RedisConf{Host: dbtest.RedisAddr(), Type: "node"})
	suffix := strings.ToLower(ids.Real("t_"))
	f := &fixture{
		t:      t,
		db:     db,
		rds:    rds,
		orgID:  "org_" + suffix,
		projID: "prj_" + suffix,
		keyID:  "key_" + suffix,
		clk:    clock.NewFake(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)),
	}
	key, hash, last4 := apikey.Generate()
	f.key, f.keyHash = key, hash
	mustExec(t, db, `INSERT INTO organizations (id, name, status) VALUES ($1, 'Acme', 'active')`, f.orgID)
	mustExec(t, db, `INSERT INTO projects (id, org_id, name, status) VALUES ($1, $2, 'Default', 'active')`, f.projID, f.orgID)
	mustExec(t, db, `INSERT INTO api_keys (key_id, org_id, project_id, name, key_hash, last4, status, created_by)
		VALUES ($1, $2, $3, 'default', $4, $5, 'active', 'usr_test')`, f.keyID, f.orgID, f.projID, f.keyHash, last4)
	f.auth = auth.New(db, rds, auth.Config{CacheTTL: apikey.AuthCachePositiveTTL, NegativeTTL: apikey.AuthCacheNegativeTTL}, f.clk)
	f.authNoRedis = auth.New(db, nil, auth.Config{}, f.clk)
	return f
}

func mustExec(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatalf("exec %q: %v", q, err)
	}
}

func bearer(k string) string { return "Bearer " + k }

// closedRedisAddr returns an address with nothing listening for simulating a
// Redis outage.
func closedRedisAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	return addr
}

// T-AUTH-02: missing/malformed headers, unknown keys and the key/project/org
// state machine produce the documented error codes (PG fallback path).
func TestAuthenticate_HeaderAndStateErrors(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		header     func(f *fixture) string
		mutate     func(f *fixture)
		wantStatus int
		wantCode   string
	}{
		{
			name:       "missing header",
			header:     func(*fixture) string { return "" },
			wantStatus: 401, wantCode: "missing_api_key",
		},
		{
			name:       "wrong scheme",
			header:     func(f *fixture) string { return "Token " + f.key },
			wantStatus: 401, wantCode: "missing_api_key",
		},
		{
			name:       "empty bearer",
			header:     func(*fixture) string { return "Bearer " },
			wantStatus: 401, wantCode: "missing_api_key",
		},
		{
			name:       "non sk prefix",
			header:     func(*fixture) string { return "Bearer not-a-platform-key" },
			wantStatus: 401, wantCode: "invalid_api_key",
		},
		{
			name:       "unknown key",
			header:     func(*fixture) string { return bearer("sk-" + strings.Repeat("A", 43)) },
			wantStatus: 401, wantCode: "invalid_api_key",
		},
		{
			name:   "revoked key",
			header: func(f *fixture) string { return bearer(f.key) },
			mutate: func(f *fixture) {
				mustExec(t, f.db, `UPDATE api_keys SET status = 'revoked', revoked_at = now() WHERE key_id = $1`, f.keyID)
			},
			wantStatus: 401, wantCode: "api_key_revoked",
		},
		{
			name:   "disabled key",
			header: func(f *fixture) string { return bearer(f.key) },
			mutate: func(f *fixture) {
				mustExec(t, f.db, `UPDATE api_keys SET status = 'disabled' WHERE key_id = $1`, f.keyID)
			},
			wantStatus: 401, wantCode: "api_key_disabled",
		},
		{
			name:   "expired key",
			header: func(f *fixture) string { return bearer(f.key) },
			mutate: func(f *fixture) {
				mustExec(t, f.db, `UPDATE api_keys SET expires_at = $2 WHERE key_id = $1`, f.keyID, f.clk.Now().Add(-time.Second))
			},
			wantStatus: 401, wantCode: "api_key_expired",
		},
		{
			name:   "archived project",
			header: func(f *fixture) string { return bearer(f.key) },
			mutate: func(f *fixture) {
				mustExec(t, f.db, `UPDATE projects SET status = 'archived', archived_at = now() WHERE id = $1`, f.projID)
			},
			wantStatus: 403, wantCode: "project_archived",
		},
		{
			name:   "suspended org",
			header: func(f *fixture) string { return bearer(f.key) },
			mutate: func(f *fixture) {
				mustExec(t, f.db, `UPDATE organizations SET status = 'suspended' WHERE id = $1`, f.orgID)
			},
			wantStatus: 403, wantCode: "organization_suspended",
		},
		{
			name:   "deleted org",
			header: func(f *fixture) string { return bearer(f.key) },
			mutate: func(f *fixture) {
				mustExec(t, f.db, `UPDATE organizations SET status = 'deleted', deleted_at = now() WHERE id = $1`, f.orgID)
			},
			wantStatus: 401, wantCode: "invalid_api_key",
		},
		{
			name:   "soft-deleted key",
			header: func(f *fixture) string { return bearer(f.key) },
			mutate: func(f *fixture) {
				mustExec(t, f.db, `UPDATE api_keys SET deleted_at = now() WHERE key_id = $1`, f.keyID)
			},
			wantStatus: 401, wantCode: "invalid_api_key",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			if tc.mutate != nil {
				tc.mutate(f)
			}
			p, appErr := f.authNoRedis.Authenticate(context.Background(), tc.header(f))
			if appErr == nil {
				t.Fatalf("Authenticate succeeded with %+v, want error %s", p, tc.wantCode)
			}
			if appErr.Status != tc.wantStatus || appErr.Code != tc.wantCode {
				t.Fatalf("error = %d %s, want %d %s", appErr.Status, appErr.Code, tc.wantStatus, tc.wantCode)
			}
		})
	}
}

// T-AUTH-02/T-AUTH-03 happy path returns the principal for an active key.
func TestAuthenticate_ActiveKey(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	p, appErr := f.auth.Authenticate(context.Background(), bearer(f.key))
	if appErr != nil {
		t.Fatalf("Authenticate: %v", appErr)
	}
	if p.KeyID != f.keyID || p.ProjectID != f.projID || p.OrgID != f.orgID {
		t.Fatalf("principal = %+v", p)
	}
}

// T-AUTH-03: the first call fills apikey:auth:<sha256> with the canonical
// positive entry (apikey.AuthCacheEntry JSON, "status" field, TTL 60s) and a
// second call is served from Redis without PG.
func TestAuthenticate_PositiveCacheServesWithoutPG(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	cacheKey := apikey.AuthCacheKey(f.keyHash)

	if _, appErr := f.auth.Authenticate(ctx, bearer(f.key)); appErr != nil {
		t.Fatalf("first Authenticate: %v", appErr)
	}
	raw, err := f.rds.GetCtx(ctx, cacheKey)
	if err != nil || raw == "" {
		t.Fatalf("cache entry missing at %s: %q %v", cacheKey, raw, err)
	}
	if raw == apikey.AuthCacheNegativeValue {
		t.Fatal("positive entry stored as the negative sentinel")
	}
	// The stored JSON is the canonical apikey.AuthCacheEntry shape: a "status"
	// field (not "key_status") plus ids and project/org status.
	var wire map[string]any
	if err := json.Unmarshal([]byte(raw), &wire); err != nil {
		t.Fatalf("cache value is not JSON: %v (%q)", err, raw)
	}
	if wire["key_id"] != f.keyID || wire["project_id"] != f.projID || wire["org_id"] != f.orgID {
		t.Fatalf("cache entry ids = %v", wire)
	}
	if wire["status"] != "active" || wire["project_status"] != "active" || wire["org_status"] != "active" {
		t.Fatalf("cache entry statuses = %v", wire)
	}
	if _, hasKeyStatus := wire["key_status"]; hasKeyStatus {
		t.Fatalf("cache entry uses stale key_status field: %v", wire)
	}
	entry, found, err := apikey.DecodeAuthCacheEntry(raw)
	if err != nil || !found || entry.KeyID != f.keyID || entry.KeyStatus != "active" {
		t.Fatalf("DecodeAuthCacheEntry = %+v found=%v err=%v", entry, found, err)
	}
	ttl, err := f.rds.TtlCtx(ctx, cacheKey)
	if err != nil {
		t.Fatal(err)
	}
	if ttl <= 0 || ttl > int(apikey.AuthCachePositiveTTL/time.Second) {
		t.Fatalf("positive cache TTL = %d, want (0,60]", ttl)
	}

	// Delete the key from PG: the cached entry still serves the principal
	// until the TTL (or an explicit cache delete on status change).
	mustExec(t, f.db, `DELETE FROM api_keys WHERE key_id = $1`, f.keyID)
	p, appErr := f.auth.Authenticate(ctx, bearer(f.key))
	if appErr != nil {
		t.Fatalf("cached Authenticate: %v", appErr)
	}
	if p.KeyID != f.keyID {
		t.Fatalf("principal = %+v", p)
	}
}

// T-AUTH-03: unknown keys are negatively cached with the shared sentinel
// apikey.AuthCacheNegativeValue ("!not_found") for the negative TTL (5s), so
// a second lookup does not touch PG and stays 401 invalid_api_key.
func TestAuthenticate_NegativeCache(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	unknown := "sk-" + strings.Repeat("B", 43)
	cacheKey := apikey.AuthCacheKey(apikey.Hash(unknown))

	if _, appErr := f.auth.Authenticate(ctx, bearer(unknown)); appErr == nil || appErr.Code != "invalid_api_key" {
		t.Fatalf("unknown key error = %v", appErr)
	}
	raw, err := f.rds.GetCtx(ctx, cacheKey)
	if err != nil || raw == "" {
		t.Fatalf("negative cache entry missing: %q %v", raw, err)
	}
	if raw != "!not_found" {
		t.Fatalf("negative cache value = %q, want !not_found", raw)
	}
	if raw != apikey.AuthCacheNegativeValue {
		t.Fatalf("negative cache value = %q, want %q", raw, apikey.AuthCacheNegativeValue)
	}
	if entry, found, err := apikey.DecodeAuthCacheEntry(raw); err != nil || found {
		t.Fatalf("DecodeAuthCacheEntry(negative) = %+v found=%v err=%v", entry, found, err)
	}
	ttl, err := f.rds.TtlCtx(ctx, cacheKey)
	if err != nil {
		t.Fatal(err)
	}
	if ttl <= 0 || ttl > int(apikey.AuthCacheNegativeTTL/time.Second) {
		t.Fatalf("negative cache TTL = %d, want (0,5]", ttl)
	}
	// Close the DB so any PG hit would fail closed with 503; the cached
	// negative entry still yields 401 invalid_api_key.
	_ = f.db.Close()
	_, appErr := f.auth.Authenticate(ctx, bearer(unknown))
	if appErr == nil || appErr.Code != "invalid_api_key" {
		t.Fatalf("cached unknown key error = %v, want invalid_api_key", appErr)
	}
}

// T-AUTH-03: a malformed cache value, or a positive entry with a missing
// key_id or unknown status, is treated as a cache miss and refetched from PG
// (never trusted, never surfaced as 503).
func TestAuthenticate_UntrustedCacheTreatedAsMiss(t *testing.T) {
	t.Parallel()
	values := []string{
		"{not json",
		`{"key_id":"","status":"active","project_id":"p","org_id":"o"}`,
		`{"key_id":"key_x","status":"weird","project_id":"p","org_id":"o"}`,
		`{"not_found":true}`,
	}
	for _, bad := range values {
		bad := bad
		t.Run(bad, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			ctx := context.Background()
			cacheKey := apikey.AuthCacheKey(f.keyHash)
			if err := f.rds.SetexCtx(ctx, cacheKey, bad, 60); err != nil {
				t.Fatal(err)
			}
			p, appErr := f.auth.Authenticate(ctx, bearer(f.key))
			if appErr != nil {
				t.Fatalf("Authenticate with untrusted cache %q: %v", bad, appErr)
			}
			if p.KeyID != f.keyID {
				t.Fatalf("principal = %+v", p)
			}
			// The bad value was overwritten with the canonical positive entry.
			raw, err := f.rds.GetCtx(ctx, cacheKey)
			if err != nil || raw == bad {
				t.Fatalf("cache not refilled: %q %v", raw, err)
			}
			if entry, found, err := apikey.DecodeAuthCacheEntry(raw); err != nil || !found || entry.KeyID != f.keyID {
				t.Fatalf("refilled entry = %+v found=%v err=%v", entry, found, err)
			}
		})
	}
}

// T-AUTH-03: invalidating via the shared apikey.InvalidateAuthCache (as the
// control plane does on key/project changes) makes the next request see the
// new PG state immediately.
func TestAuthenticate_InvalidateAuthCache(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()

	if _, appErr := f.auth.Authenticate(ctx, bearer(f.key)); appErr != nil {
		t.Fatalf("first Authenticate: %v", appErr)
	}
	mustExec(t, f.db, `UPDATE api_keys SET status = 'revoked', revoked_at = now() WHERE key_id = $1`, f.keyID)
	if err := apikey.InvalidateAuthCache(ctx, f.rds, f.keyHash); err != nil {
		t.Fatalf("InvalidateAuthCache: %v", err)
	}
	_, appErr := f.auth.Authenticate(ctx, bearer(f.key))
	if appErr == nil || appErr.Code != "api_key_revoked" {
		t.Fatalf("after invalidation: %v, want api_key_revoked", appErr)
	}
}

// T-AUTH-03: a Redis reader error falls back to PG and succeeds. We point the
// cache at a closed port to simulate Redis being down.
func TestAuthenticate_RedisDownFallsBackToPG(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	down := redis.MustNewRedis(redis.RedisConf{Host: closedRedisAddr(t), Type: "node", NonBlock: true, PingTimeout: 100 * time.Millisecond})
	a := auth.New(f.db, down, auth.Config{}, f.clk)

	p, appErr := a.Authenticate(context.Background(), bearer(f.key))
	if appErr != nil {
		t.Fatalf("Authenticate with Redis down: %v", appErr)
	}
	if p.KeyID != f.keyID {
		t.Fatalf("principal = %+v", p)
	}
}

// T-AUTH-03 fail-closed: Redis down and PG unreachable with no cache entry →
// 503 service_unavailable.
func TestAuthenticate_PGDownFailsClosed(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	// Close the DB connection pool so every query fails immediately.
	_ = db.Close()
	down := redis.MustNewRedis(redis.RedisConf{Host: closedRedisAddr(t), Type: "node", NonBlock: true, PingTimeout: 100 * time.Millisecond})
	a := auth.New(db, down, auth.Config{}, clock.System{})

	_, appErr := a.Authenticate(context.Background(), bearer("sk-"+strings.Repeat("C", 43)))
	if appErr == nil || appErr.Status != 503 || appErr.Code != "service_unavailable" {
		t.Fatalf("error = %v, want 503 service_unavailable", appErr)
	}
}

// T-AUTH-03: the expiry decision is evaluated against the current clock even
// when the entry is cached, so an expired cached key is rejected.
func TestAuthenticate_CachedKeyRespectsExpiry(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	exp := f.clk.Now().Add(30 * time.Second)
	mustExec(t, f.db, `UPDATE api_keys SET expires_at = $2 WHERE key_id = $1`, f.keyID, exp)

	if _, appErr := f.auth.Authenticate(ctx, bearer(f.key)); appErr != nil {
		t.Fatalf("fresh key: %v", appErr)
	}
	// The cached positive entry carries expires_at.
	raw, err := f.rds.GetCtx(ctx, apikey.AuthCacheKey(f.keyHash))
	if err != nil {
		t.Fatal(err)
	}
	entry, found, err := apikey.DecodeAuthCacheEntry(raw)
	if err != nil || !found || entry.ExpiresAt == nil || !entry.ExpiresAt.Equal(exp) {
		t.Fatalf("cached entry = %+v found=%v err=%v", entry, found, err)
	}
	f.clk.Advance(31 * time.Second)
	_, appErr := f.auth.Authenticate(ctx, bearer(f.key))
	if appErr == nil || appErr.Code != "api_key_expired" {
		t.Fatalf("after expiry: %v, want api_key_expired", appErr)
	}
}

// The authenticator reads a positive entry written by another party (e.g. a
// control-plane cache fill) using the shared apikey format without hitting PG.
func TestAuthenticate_ReadsSharedFormatWrittenExternally(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	exp := f.clk.Now().Add(time.Hour)
	entry := apikey.AuthCacheEntry{
		KeyID: f.keyID, OrgID: f.orgID, ProjectID: f.projID,
		KeyStatus: "active", ProjectStatus: "archived", OrgStatus: "active",
		ExpiresAt: &exp, Last4: f.key[len(f.key)-4:],
	}
	if err := f.rds.SetexCtx(ctx, apikey.AuthCacheKey(f.keyHash), apikey.EncodeAuthCacheEntry(entry), 60); err != nil {
		t.Fatal(err)
	}
	_, appErr := f.auth.Authenticate(ctx, bearer(f.key))
	if appErr == nil || appErr.Status != 403 || appErr.Code != "project_archived" {
		t.Fatalf("error = %v, want 403 project_archived from cached entry", appErr)
	}
}

// T-OBS-03 / §3.1: an auth request that misses or cannot read the Redis cache
// and falls back to PostgreSQL increments the fallback hook; a positive cache
// hit does not.
func TestAuthenticate_FallbackHookOnCacheMissAndRedisError(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	calls := 0
	a := auth.New(f.db, f.rds, auth.Config{FallbackHook: func() { calls++ }}, f.clk)
	// First call: cache miss -> PG fallback -> hook fires once.
	if _, appErr := a.Authenticate(context.Background(), bearer(f.key)); appErr != nil {
		t.Fatalf("first auth: %v", appErr)
	}
	if calls != 1 {
		t.Fatalf("fallback hook calls after cold cache = %d, want 1", calls)
	}
	// Second call: positive cache hit -> no fallback.
	if _, appErr := a.Authenticate(context.Background(), bearer(f.key)); appErr != nil {
		t.Fatalf("second auth: %v", appErr)
	}
	if calls != 1 {
		t.Fatalf("fallback hook calls after warm cache = %d, want 1", calls)
	}
	// Redis down -> fallback to PG -> hook fires again.
	down := redis.MustNewRedis(redis.RedisConf{Host: closedRedisAddr(t), Type: "node", NonBlock: true, PingTimeout: 100 * time.Millisecond})
	a2 := auth.New(f.db, down, auth.Config{FallbackHook: func() { calls++ }}, f.clk)
	if _, appErr := a2.Authenticate(context.Background(), bearer(f.key)); appErr != nil {
		t.Fatalf("auth with redis down: %v", appErr)
	}
	if calls != 2 {
		t.Fatalf("fallback hook calls after redis error = %d, want 2", calls)
	}
}
