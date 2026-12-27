package server_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/apikey"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
	"github.com/poorCode/sass-platform/backend/internal/testutil/fakerouter"
)

// personalKey is a seeded Personal API Key fixture bound to a project.
type personalKey struct {
	keyID   string
	memID   string
	userID  string
	key     string
	hash    string
	last4   string
	project string
}

// seedPersonalKey inserts an active user + active viewer membership in e.orgID
// and a personal_api_keys row bound to projectID (default e.projID).
func seedPersonalKey(t *testing.T, e *fullEnv, projectID string) personalKey {
	t.Helper()
	if projectID == "" {
		projectID = e.projID
	}
	suffix := strings.ToLower(ids.Real("p_"))
	pk := personalKey{
		keyID:   "pky_" + suffix,
		memID:   "mem_" + suffix,
		userID:  "usr_" + suffix,
		project: projectID,
	}
	pk.key, pk.hash, pk.last4 = apikey.Generate()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO users (user_id, email, password_hash, status) VALUES ($1, $2, 'x', 'active')`,
			[]any{pk.userID, "personal-" + suffix + "@example.com"}},
		{`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ($1, $2, $3, 'viewer', 'active')`,
			[]any{pk.memID, pk.userID, e.orgID}},
		{`INSERT INTO personal_api_keys (key_id, org_id, user_id, project_id, key_hash, last4, status)
			VALUES ($1, $2, $3, $4, $5, $6, 'active')`,
			[]any{pk.keyID, e.orgID, pk.userID, projectID, pk.hash, pk.last4}},
	} {
		if _, err := e.db.Exec(q.sql, q.args...); err != nil {
			t.Fatalf("seed personal key: %v", err)
		}
	}
	t.Cleanup(func() {
		ctx := context.Background()
		keys := []string{apikey.AuthCacheKey(pk.hash), ratelimit.PersonalQuotaCacheKey(e.orgID, pk.userID)}
		// Remove the member's personal pt counters too: the shared test Redis
		// must not retain quota:personal:<org>:<user>:<yyyymm> keys for the
		// daily reconciliation job (or other unfiltered scans) to pick up.
		var cur uint64
		for {
			ks, next, err := e.rds.ScanCtx(ctx, cur, ratelimit.PersonalQuotaPrefix(e.orgID, pk.userID)+"*", 500)
			if err != nil {
				break
			}
			keys = append(keys, ks...)
			if next == 0 {
				break
			}
			cur = next
		}
		_, _ = e.rds.DelCtx(ctx, keys...)
	})
	return pk
}

func invalidatePersonalCache(t *testing.T, e *fullEnv, hash string) {
	t.Helper()
	if err := apikey.InvalidateAuthCache(context.Background(), e.rds, hash); err != nil {
		t.Fatalf("InvalidateAuthCache: %v", err)
	}
}

func expectV1Error(t *testing.T, resp *http.Response, wantStatus int, wantCode string) {
	t.Helper()
	body := readBody(t, resp)
	if resp.StatusCode != wantStatus {
		t.Fatalf("status = %d, want %d (%s)", resp.StatusCode, wantStatus, body)
	}
	env := decodeErr(t, body)
	if env.Error.Code != wantCode {
		t.Fatalf("error.code = %q, want %q (%s)", env.Error.Code, wantCode, body)
	}
}

// T-PQ-01: an active Personal API Key authenticates, runs the full pipeline on
// its bound Project, records the personal key id as the call's API key and
// updates personal_api_keys.last_used_at.
func TestHTTP_PersonalKeyAuth_ActiveKeyUsesBoundProject(t *testing.T) {
	routerURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioNonStreamOK})
	e := startFullServer(t, withRouter(routerURL))
	pk := seedPersonalKey(t, e, "")

	// Authenticated read endpoints accept the personal key.
	resp := e.do(http.MethodGet, "/v1/models", nil, authHeader(pk.key))
	if body := readBody(t, resp); resp.StatusCode != http.StatusOK {
		t.Fatalf("/v1/models with personal key = %d %s", resp.StatusCode, body)
	}

	// Full inference pipeline on the bound project.
	resp = e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(pk.key))
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("chat completions with personal key = %d %s", resp.StatusCode, body)
	}
	ev := waitEvent(t, e, resp.Header.Get("x-request-id"))
	if ev.CallRecord.OrgID != e.orgID || ev.CallRecord.ProjectID != e.projID || ev.CallRecord.APIKeyID != pk.keyID {
		t.Fatalf("call record ids = %+v, want org=%s project=%s key=%s", ev.CallRecord, e.orgID, e.projID, pk.keyID)
	}
	if ev.UsageEvent == nil || ev.UsageEvent.APIKeyID != pk.keyID || ev.UsageEvent.ProjectID != e.projID {
		t.Fatalf("usage event = %+v, want personal key %s on bound project", ev.UsageEvent, pk.keyID)
	}

	// last_used_at is touched asynchronously for personal keys.
	deadline := time.Now().Add(2 * time.Second)
	for {
		var lastUsed *time.Time
		if err := e.db.QueryRow(`SELECT last_used_at FROM personal_api_keys WHERE key_id = $1`, pk.keyID).Scan(&lastUsed); err != nil {
			t.Fatalf("query last_used_at: %v", err)
		}
		if lastUsed != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("personal_api_keys.last_used_at was not updated")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// T-PQ-01: revoked / expired personal keys are 401 with the project-key codes.
func TestHTTP_PersonalKeyAuth_RevokedAndExpired(t *testing.T) {
	e := startFullServer(t)

	revoked := seedPersonalKey(t, e, "")
	if _, err := e.db.Exec(`UPDATE personal_api_keys SET status = 'revoked', revoked_at = now() WHERE key_id = $1`, revoked.keyID); err != nil {
		t.Fatal(err)
	}
	expectV1Error(t, e.do(http.MethodGet, "/v1/models", nil, authHeader(revoked.key)), http.StatusUnauthorized, "api_key_revoked")

	expired := seedPersonalKey(t, e, "")
	// expires_at is evaluated against the gateway clock (the harness uses a
	// fake clock pinned to 2026-06-01 12:00 UTC).
	if _, err := e.db.Exec(`UPDATE personal_api_keys SET expires_at = $2 WHERE key_id = $1`, expired.keyID, e.clk.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	expectV1Error(t, e.do(http.MethodGet, "/v1/models", nil, authHeader(expired.key)), http.StatusUnauthorized, "api_key_expired")
}

// T-PQ-01: a removed membership or disabled user yields 401 invalid_api_key,
// recovers after re-activation (+ cache invalidation as the control plane
// does), and never changes the stored key status to revoked.
func TestHTTP_PersonalKeyAuth_MembershipRemovedAndUserDisabledRecover(t *testing.T) {
	e := startFullServer(t)

	// Membership removed -> 401 invalid_api_key; re-added -> works again.
	pk := seedPersonalKey(t, e, "")
	resp := e.do(http.MethodGet, "/v1/models", nil, authHeader(pk.key))
	if body := readBody(t, resp); resp.StatusCode != http.StatusOK {
		t.Fatalf("active personal key = %d %s", resp.StatusCode, body)
	}
	if _, err := e.db.Exec(`UPDATE memberships SET status = 'removed', deleted_at = now() WHERE mem_id = $1`, pk.memID); err != nil {
		t.Fatal(err)
	}
	invalidatePersonalCache(t, e, pk.hash)
	expectV1Error(t, e.do(http.MethodGet, "/v1/models", nil, authHeader(pk.key)), http.StatusUnauthorized, "invalid_api_key")
	if _, err := e.db.Exec(`UPDATE memberships SET status = 'active', deleted_at = NULL WHERE mem_id = $1`, pk.memID); err != nil {
		t.Fatal(err)
	}
	invalidatePersonalCache(t, e, pk.hash)
	resp = e.do(http.MethodGet, "/v1/models", nil, authHeader(pk.key))
	if body := readBody(t, resp); resp.StatusCode != http.StatusOK {
		t.Fatalf("re-activated membership = %d %s", resp.StatusCode, body)
	}

	// Disabled user -> 401 invalid_api_key; re-enabled -> works again.
	if _, err := e.db.Exec(`UPDATE users SET status = 'disabled' WHERE user_id = $1`, pk.userID); err != nil {
		t.Fatal(err)
	}
	invalidatePersonalCache(t, e, pk.hash)
	expectV1Error(t, e.do(http.MethodGet, "/v1/models", nil, authHeader(pk.key)), http.StatusUnauthorized, "invalid_api_key")
	if _, err := e.db.Exec(`UPDATE users SET status = 'active' WHERE user_id = $1`, pk.userID); err != nil {
		t.Fatal(err)
	}
	invalidatePersonalCache(t, e, pk.hash)
	resp = e.do(http.MethodGet, "/v1/models", nil, authHeader(pk.key))
	if body := readBody(t, resp); resp.StatusCode != http.StatusOK {
		t.Fatalf("re-enabled user = %d %s", resp.StatusCode, body)
	}

	// The key was never auto-revoked by membership/user state.
	var status string
	if err := e.db.QueryRow(`SELECT status FROM personal_api_keys WHERE key_id = $1`, pk.keyID).Scan(&status); err != nil || status != "active" {
		t.Fatalf("key status = %q (%v), want active", status, err)
	}
}

// T-PQ-01: archived bound project -> 403 project_archived; suspended org ->
// 403 organization_suspended; deleted org -> 401 invalid_api_key. Check order
// is key state -> membership/user -> project -> org.
func TestHTTP_PersonalKeyAuth_ProjectArchivedOrgSuspendedAndOrder(t *testing.T) {
	e := startFullServer(t)
	pk := seedPersonalKey(t, e, "")

	// Project archived -> 403 project_archived; unarchived (+invalidation) recovers.
	if _, err := e.db.Exec(`UPDATE projects SET status = 'archived', archived_at = now() WHERE id = $1`, pk.project); err != nil {
		t.Fatal(err)
	}
	invalidatePersonalCache(t, e, pk.hash)
	expectV1Error(t, e.do(http.MethodGet, "/v1/models", nil, authHeader(pk.key)), http.StatusForbidden, "project_archived")

	// Archived project + suspended org -> project check wins.
	if _, err := e.db.Exec(`UPDATE organizations SET status = 'suspended' WHERE id = $1`, e.orgID); err != nil {
		t.Fatal(err)
	}
	invalidatePersonalCache(t, e, pk.hash)
	expectV1Error(t, e.do(http.MethodGet, "/v1/models", nil, authHeader(pk.key)), http.StatusForbidden, "project_archived")

	// Membership inactive outranks project/org state (401 invalid_api_key).
	if _, err := e.db.Exec(`UPDATE memberships SET status = 'removed', deleted_at = now() WHERE mem_id = $1`, pk.memID); err != nil {
		t.Fatal(err)
	}
	invalidatePersonalCache(t, e, pk.hash)
	expectV1Error(t, e.do(http.MethodGet, "/v1/models", nil, authHeader(pk.key)), http.StatusUnauthorized, "invalid_api_key")

	// Revoked key outranks everything (401 api_key_revoked).
	if _, err := e.db.Exec(`UPDATE personal_api_keys SET status = 'revoked', revoked_at = now() WHERE key_id = $1`, pk.keyID); err != nil {
		t.Fatal(err)
	}
	invalidatePersonalCache(t, e, pk.hash)
	expectV1Error(t, e.do(http.MethodGet, "/v1/models", nil, authHeader(pk.key)), http.StatusUnauthorized, "api_key_revoked")

	// Restore key + membership + project: org still suspended -> 403 organization_suspended.
	if _, err := e.db.Exec(`UPDATE personal_api_keys SET status = 'active', revoked_at = NULL WHERE key_id = $1`, pk.keyID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`UPDATE memberships SET status = 'active', deleted_at = NULL WHERE mem_id = $1`, pk.memID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`UPDATE projects SET status = 'active', archived_at = NULL WHERE id = $1`, pk.project); err != nil {
		t.Fatal(err)
	}
	invalidatePersonalCache(t, e, pk.hash)
	expectV1Error(t, e.do(http.MethodGet, "/v1/models", nil, authHeader(pk.key)), http.StatusForbidden, "organization_suspended")

	// Org deleted -> 401 invalid_api_key.
	if _, err := e.db.Exec(`UPDATE organizations SET status = 'deleted', deleted_at = now() WHERE id = $1`, e.orgID); err != nil {
		t.Fatal(err)
	}
	invalidatePersonalCache(t, e, pk.hash)
	expectV1Error(t, e.do(http.MethodGet, "/v1/models", nil, authHeader(pk.key)), http.StatusUnauthorized, "invalid_api_key")
}

// T-PQ-01: positive cache (60s) serves without PG; deleting the cache entry
// makes a rotation/revocation visible immediately. Negative cache (5s) for an
// unknown key also ends when the entry is invalidated.
func TestHTTP_PersonalKeyAuth_AuthCacheHitAndImmediateInvalidation(t *testing.T) {
	e := startFullServer(t)
	pk := seedPersonalKey(t, e, "")

	// Prime the positive cache.
	resp := e.do(http.MethodGet, "/v1/models", nil, authHeader(pk.key))
	if body := readBody(t, resp); resp.StatusCode != http.StatusOK {
		t.Fatalf("priming request = %d %s", resp.StatusCode, body)
	}
	raw, err := e.rds.GetCtx(context.Background(), apikey.AuthCacheKey(pk.hash))
	if err != nil || raw == "" || raw == apikey.AuthCacheNegativeValue {
		t.Fatalf("positive cache entry missing: %q %v", raw, err)
	}
	entry, found, err := apikey.DecodeAuthCacheEntry(raw)
	if err != nil || !found || entry.KeyKind != apikey.KeyKindPersonal || entry.UserID != pk.userID ||
		entry.MembershipStatus != "active" || entry.UserStatus != "active" {
		t.Fatalf("personal cache entry = %+v found=%v err=%v", entry, found, err)
	}
	// Cache hit keeps serving even if PG changes without invalidation (bounded
	// by the 60s positive TTL; the control plane always invalidates).
	if _, err := e.db.Exec(`UPDATE personal_api_keys SET status = 'revoked', revoked_at = now() WHERE key_id = $1`, pk.keyID); err != nil {
		t.Fatal(err)
	}
	resp = e.do(http.MethodGet, "/v1/models", nil, authHeader(pk.key))
	if body := readBody(t, resp); resp.StatusCode != http.StatusOK {
		t.Fatalf("cached personal key = %d %s, want 200 from positive cache", resp.StatusCode, body)
	}
	// Rotation/revocation invalidates the entry -> immediate 401 api_key_revoked.
	invalidatePersonalCache(t, e, pk.hash)
	expectV1Error(t, e.do(http.MethodGet, "/v1/models", nil, authHeader(pk.key)), http.StatusUnauthorized, "api_key_revoked")

	// Negative cache: unknown key -> 401 and !not_found cached; creating the
	// key without invalidation stays 401, after invalidation it authenticates.
	futureKey, futureHash, futureLast4 := apikey.Generate()
	expectV1Error(t, e.do(http.MethodGet, "/v1/models", nil, authHeader(futureKey)), http.StatusUnauthorized, "invalid_api_key")
	neg, err := e.rds.GetCtx(context.Background(), apikey.AuthCacheKey(futureHash))
	if err != nil || neg != apikey.AuthCacheNegativeValue {
		t.Fatalf("negative cache entry = %q %v, want %q", neg, err, apikey.AuthCacheNegativeValue)
	}
	t.Cleanup(func() { _, _ = e.rds.DelCtx(context.Background(), apikey.AuthCacheKey(futureHash)) })
	if _, err := e.db.Exec(`INSERT INTO personal_api_keys (key_id, org_id, user_id, project_id, key_hash, last4, status)
		VALUES ($1, $2, $3, $4, $5, $6, 'active')`,
		"pky_"+strings.ToLower(ids.Real("f_")), e.orgID, pk.userID, pk.project, futureHash, futureLast4); err != nil {
		t.Fatal(err)
	}
	expectV1Error(t, e.do(http.MethodGet, "/v1/models", nil, authHeader(futureKey)), http.StatusUnauthorized, "invalid_api_key")
	if err := apikey.InvalidateAuthCache(context.Background(), e.rds, futureHash); err != nil {
		t.Fatal(err)
	}
	resp = e.do(http.MethodGet, "/v1/models", nil, authHeader(futureKey))
	if body := readBody(t, resp); resp.StatusCode != http.StatusOK {
		t.Fatalf("new personal key after invalidation = %d %s", resp.StatusCode, body)
	}
}

// T-PQ-01: rotating (revoke + re-insert with a new hash, as the console does)
// makes the old key fail with api_key_revoked and the new key authenticate on
// the rebound project.
func TestHTTP_PersonalKeyAuth_RotateOldFailsNewWorks(t *testing.T) {
	e := startFullServer(t)
	// A second active project created later; the personal key rebinds to the
	// earliest active project (projID) after rotation.
	pk := seedPersonalKey(t, e, "")
	resp := e.do(http.MethodGet, "/v1/models", nil, authHeader(pk.key))
	if body := readBody(t, resp); resp.StatusCode != http.StatusOK {
		t.Fatalf("old key priming = %d %s", resp.StatusCode, body)
	}

	newKey, newHash, newLast4 := apikey.Generate()
	newID := "pky_" + strings.ToLower(ids.Real("r_"))
	tx, err := e.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`UPDATE personal_api_keys SET status = 'revoked', revoked_at = now(), updated_at = now() WHERE key_id = $1`, pk.keyID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`INSERT INTO personal_api_keys (key_id, org_id, user_id, project_id, key_hash, last4, status)
		VALUES ($1, $2, $3, $4, $5, $6, 'active')`, newID, e.orgID, pk.userID, pk.project, newHash, newLast4); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = e.rds.DelCtx(context.Background(), apikey.AuthCacheKey(newHash)) })
	// The console invalidates the old key's cached auth entry after commit.
	invalidatePersonalCache(t, e, pk.hash)

	expectV1Error(t, e.do(http.MethodGet, "/v1/models", nil, authHeader(pk.key)), http.StatusUnauthorized, "api_key_revoked")
	resp = e.do(http.MethodGet, "/v1/models", nil, authHeader(newKey))
	if body := readBody(t, resp); resp.StatusCode != http.StatusOK {
		t.Fatalf("rotated key = %d %s", resp.StatusCode, body)
	}
}
