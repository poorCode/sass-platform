package auth_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/apikey"
)

// seedPersonalKey creates an active user + viewer membership in f.orgID and a
// Personal API Key bound to f.projID, returning the key plaintext, hash and ids.
func seedPersonalKey(t *testing.T, f *fixture) (key, hash, keyID, userID, memID string) {
	t.Helper()
	key, hash, last4 := apikey.Generate()
	keyID = "pky_" + f.keyID[len("key_"):]
	userID = "usr_" + f.keyID[len("key_"):]
	memID = "mem_" + f.keyID[len("key_"):]
	mustExec(t, f.db, `INSERT INTO users (user_id, email, password_hash, status) VALUES ($1, $2, 'x', 'active')`,
		userID, strings.ToLower(userID)+"@example.com")
	mustExec(t, f.db, `INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ($1, $2, $3, 'viewer', 'active')`,
		memID, userID, f.orgID)
	mustExec(t, f.db, `INSERT INTO personal_api_keys (key_id, org_id, user_id, project_id, key_hash, last4, status)
		VALUES ($1, $2, $3, $4, $5, $6, 'active')`, keyID, f.orgID, userID, f.projID, hash, last4)
	t.Cleanup(func() { _ = apikey.InvalidateAuthCache(context.Background(), f.rds, hash) })
	return key, hash, keyID, userID, memID
}

func personalFixture(t *testing.T) (*fixture, string, string, string, string, string) {
	t.Helper()
	f := newFixture(t)
	key, hash, keyID, userID, memID := seedPersonalKey(t, f)
	return f, key, hash, keyID, userID, memID
}

// T-PQ-01: active personal key authenticates through PG, fills the cache with
// the personal entry shape (key_kind/user_id/membership_status/user_status)
// and the principal carries UserID + Personal.
func TestAuthenticate_PersonalKeyActiveAndCacheShape(t *testing.T) {
	t.Parallel()
	f, key, hash, keyID, userID, _ := personalFixture(t)
	ctx := context.Background()

	p, appErr := f.auth.Authenticate(ctx, bearer(key))
	if appErr != nil {
		t.Fatalf("Authenticate: %v", appErr)
	}
	if !p.Personal || p.UserID != userID || p.KeyID != keyID || p.ProjectID != f.projID || p.OrgID != f.orgID {
		t.Fatalf("principal = %+v, want personal key %s user %s", p, keyID, userID)
	}
	raw, err := f.rds.GetCtx(ctx, apikey.AuthCacheKey(hash))
	if err != nil || raw == "" {
		t.Fatalf("cache missing: %q %v", raw, err)
	}
	entry, found, err := apikey.DecodeAuthCacheEntry(raw)
	if err != nil || !found {
		t.Fatalf("decode = %+v found=%v err=%v", entry, found, err)
	}
	if entry.KeyKind != apikey.KeyKindPersonal || entry.UserID != userID || entry.MembershipStatus != "active" || entry.UserStatus != "active" || !entry.IsPersonal() {
		t.Fatalf("cached entry = %+v", entry)
	}
	// Positive cache hit serves without PG.
	_ = f.db.Close()
	p2, appErr := f.auth.Authenticate(ctx, bearer(key))
	if appErr != nil || p2.KeyID != keyID || !p2.Personal {
		t.Fatalf("cached Authenticate = %+v %v", p2, appErr)
	}
}

// T-PQ-01: every personal-key failure branch and the decision order (key
// state -> membership/user -> project -> org).
func TestAuthenticate_PersonalKeyDecisionBranches(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		mutate     func(t *testing.T, f *fixture, keyID, userID, memID string)
		wantStatus int
		wantCode   string
	}{
		{
			name: "revoked", wantStatus: 401, wantCode: "api_key_revoked",
			mutate: func(t *testing.T, f *fixture, keyID, _, _ string) {
				mustExec(t, f.db, `UPDATE personal_api_keys SET status = 'revoked', revoked_at = now() WHERE key_id = $1`, keyID)
			},
		},
		{
			name: "membership removed", wantStatus: 401, wantCode: "invalid_api_key",
			mutate: func(t *testing.T, f *fixture, _, _, memID string) {
				mustExec(t, f.db, `UPDATE memberships SET status = 'removed' WHERE mem_id = $1`, memID)
			},
		},
		{
			name: "membership soft deleted", wantStatus: 401, wantCode: "invalid_api_key",
			mutate: func(t *testing.T, f *fixture, _, _, memID string) {
				mustExec(t, f.db, `UPDATE memberships SET deleted_at = now() WHERE mem_id = $1`, memID)
			},
		},
		{
			name: "user disabled", wantStatus: 401, wantCode: "invalid_api_key",
			mutate: func(t *testing.T, f *fixture, _, userID, _ string) {
				mustExec(t, f.db, `UPDATE users SET status = 'disabled' WHERE user_id = $1`, userID)
			},
		},
		{
			name: "user soft deleted", wantStatus: 401, wantCode: "invalid_api_key",
			mutate: func(t *testing.T, f *fixture, _, userID, _ string) {
				mustExec(t, f.db, `UPDATE users SET deleted_at = now() WHERE user_id = $1`, userID)
			},
		},
		{
			name: "project archived", wantStatus: 403, wantCode: "project_archived",
			mutate: func(t *testing.T, f *fixture, _, _, _ string) {
				mustExec(t, f.db, `UPDATE projects SET status = 'archived', archived_at = now() WHERE id = $1`, f.projID)
			},
		},
		{
			name: "project soft deleted", wantStatus: 403, wantCode: "project_archived",
			mutate: func(t *testing.T, f *fixture, _, _, _ string) {
				mustExec(t, f.db, `UPDATE projects SET deleted_at = now() WHERE id = $1`, f.projID)
			},
		},
		{
			name: "org suspended", wantStatus: 403, wantCode: "organization_suspended",
			mutate: func(t *testing.T, f *fixture, _, _, _ string) {
				mustExec(t, f.db, `UPDATE organizations SET status = 'suspended' WHERE id = $1`, f.orgID)
			},
		},
		{
			name: "org deleted", wantStatus: 401, wantCode: "invalid_api_key",
			mutate: func(t *testing.T, f *fixture, _, _, _ string) {
				mustExec(t, f.db, `UPDATE organizations SET status = 'deleted', deleted_at = now() WHERE id = $1`, f.orgID)
			},
		},
		{
			// Order: membership/user outranks project (archived) and org.
			name: "membership removed outranks archived project and suspended org", wantStatus: 401, wantCode: "invalid_api_key",
			mutate: func(t *testing.T, f *fixture, _, _, memID string) {
				mustExec(t, f.db, `UPDATE memberships SET status = 'removed' WHERE mem_id = $1`, memID)
				mustExec(t, f.db, `UPDATE projects SET status = 'archived', archived_at = now() WHERE id = $1`, f.projID)
				mustExec(t, f.db, `UPDATE organizations SET status = 'suspended' WHERE id = $1`, f.orgID)
			},
		},
		{
			// Order: key revoked outranks everything.
			name: "revoked key outranks membership", wantStatus: 401, wantCode: "api_key_revoked",
			mutate: func(t *testing.T, f *fixture, keyID, _, memID string) {
				mustExec(t, f.db, `UPDATE personal_api_keys SET status = 'revoked' WHERE key_id = $1`, keyID)
				mustExec(t, f.db, `UPDATE memberships SET status = 'removed' WHERE mem_id = $1`, memID)
			},
		},
		{
			// Order: project archived outranks org suspended.
			name: "project archived outranks org suspended", wantStatus: 403, wantCode: "project_archived",
			mutate: func(t *testing.T, f *fixture, _, _, _ string) {
				mustExec(t, f.db, `UPDATE projects SET status = 'archived', archived_at = now() WHERE id = $1`, f.projID)
				mustExec(t, f.db, `UPDATE organizations SET status = 'suspended' WHERE id = $1`, f.orgID)
			},
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f, key, _, keyID, userID, memID := personalFixture(t)
			tc.mutate(t, f, keyID, userID, memID)
			_, appErr := f.authNoRedis.Authenticate(context.Background(), bearer(key))
			if appErr == nil || appErr.Status != tc.wantStatus || appErr.Code != tc.wantCode {
				t.Fatalf("error = %v, want %d %s", appErr, tc.wantStatus, tc.wantCode)
			}
		})
	}
}

// T-PQ-01: the cached personal entry re-evaluates membership/user status on
// every read, and a cached entry lacking key_kind/user status fields is
// untrusted (treated as a miss and refetched from PG).
func TestAuthenticate_PersonalKeyCachedEntryReevaluatesAndTolerantDecode(t *testing.T) {
	t.Parallel()
	f, key, hash, keyID, userID, _ := personalFixture(t)
	ctx := context.Background()
	if _, appErr := f.auth.Authenticate(ctx, bearer(key)); appErr != nil {
		t.Fatalf("priming auth: %v", appErr)
	}
	// Cached entry still serves while PG membership is removed (bounded by TTL;
	// invalidation makes it immediate — see TestAuthenticate_InvalidateAuthCache).
	mustExec(t, f.db, `UPDATE memberships SET status = 'removed' WHERE user_id = $1`, userID)
	if p, appErr := f.auth.Authenticate(ctx, bearer(key)); appErr != nil || p.KeyID != keyID {
		t.Fatalf("cached personal key = %+v %v, want 200 from positive cache", p, appErr)
	}
	// Invalidate -> PG sees the removed membership.
	if err := apikey.InvalidateAuthCache(ctx, f.rds, hash); err != nil {
		t.Fatal(err)
	}
	if _, appErr := f.auth.Authenticate(ctx, bearer(key)); appErr == nil || appErr.Code != "invalid_api_key" {
		t.Fatalf("after invalidation = %v, want 401 invalid_api_key", appErr)
	}

	// A personal entry missing membership/user status is untrusted -> miss ->
	// PG decides.
	bad := apikey.AuthCacheEntry{KeyID: keyID, KeyKind: apikey.KeyKindPersonal, OrgID: f.orgID, ProjectID: f.projID, UserID: userID,
		KeyStatus: "active", ProjectStatus: "active", OrgStatus: "active"}
	if err := f.rds.SetexCtx(ctx, apikey.AuthCacheKey(hash), apikey.EncodeAuthCacheEntry(bad), 60); err != nil {
		t.Fatal(err)
	}
	if _, appErr := f.auth.Authenticate(ctx, bearer(key)); appErr == nil || appErr.Code != "invalid_api_key" {
		t.Fatalf("untrusted personal entry: %v, want refetch -> 401 invalid_api_key", appErr)
	}
}

// T-PQ-01: an old project-key cache entry (no key_kind/user fields) still
// decodes as a project key, so the project-key path is unaffected by the new
// omitempty fields.
func TestAuthenticate_LegacyProjectCacheEntryStillValid(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	raw := `{"key_id":"` + f.keyID + `","org_id":"` + f.orgID + `","project_id":"` + f.projID + `","status":"active","project_status":"active","org_status":"active"}`
	if err := f.rds.SetexCtx(ctx, apikey.AuthCacheKey(f.keyHash), raw, 60); err != nil {
		t.Fatal(err)
	}
	p, appErr := f.auth.Authenticate(ctx, bearer(f.key))
	if appErr != nil {
		t.Fatalf("legacy cache entry rejected: %v", appErr)
	}
	if p.KeyID != f.keyID || p.Personal || p.UserID != "" {
		t.Fatalf("principal = %+v, want project key with empty UserID", p)
	}
}

// T-PQ-01 (M4): personal keys are active -> revoked terminal only. The schema
// CHECK forbids any other status, and the gateway decides explicitly: a
// cached personal entry with a non-active/non-revoked status is
// invalid_api_key (never api_key_disabled), and a stale ExpiresAt on a
// personal entry is ignored (no api_key_expired).
func TestAuthenticate_PersonalKeyLifecycleNoDisabledNoExpiry(t *testing.T) {
	t.Parallel()
	f, key, hash, keyID, userID, _ := personalFixture(t)
	ctx := context.Background()
	expired := f.clk.Now().Add(-time.Hour)
	base := apikey.AuthCacheEntry{
		KeyID: keyID, KeyKind: apikey.KeyKindPersonal, OrgID: f.orgID, ProjectID: f.projID,
		UserID: userID, KeyStatus: "active", ProjectStatus: "active", OrgStatus: "active",
		MembershipStatus: "active", UserStatus: "active", ExpiresAt: &expired,
	}
	write := func(e apikey.AuthCacheEntry) {
		t.Helper()
		if err := f.rds.SetexCtx(ctx, apikey.AuthCacheKey(hash), apikey.EncodeAuthCacheEntry(e), 60); err != nil {
			t.Fatal(err)
		}
	}

	// active personal key with a stale ExpiresAt still authenticates (cached).
	write(base)
	if p, appErr := f.auth.Authenticate(ctx, bearer(key)); appErr != nil || p.KeyID != keyID || !p.Personal {
		t.Fatalf("personal key with stale expires_at = %+v %v, want allowed", p, appErr)
	}
	// The PG load path never populates ExpiresAt for a personal entry.
	if _, err := f.rds.DelCtx(ctx, apikey.AuthCacheKey(hash)); err != nil {
		t.Fatal(err)
	}
	if _, appErr := f.auth.Authenticate(ctx, bearer(key)); appErr != nil {
		t.Fatalf("PG-loaded personal key: %v", appErr)
	}
	raw, err := f.rds.GetCtx(ctx, apikey.AuthCacheKey(hash))
	if err != nil {
		t.Fatal(err)
	}
	if loaded, found, err := apikey.DecodeAuthCacheEntry(raw); err != nil || !found || loaded.ExpiresAt != nil {
		t.Fatalf("PG-loaded personal cache entry = %+v found=%v err=%v, want ExpiresAt=nil", loaded, found, err)
	}

	// A cached personal entry with status "disabled" (or any status other than
	// active/revoked) is untrusted: treated as a cache miss and refetched from
	// PG (never api_key_disabled).
	for _, status := range []string{"disabled", "weird"} {
		e := base
		e.KeyStatus = status
		write(e)
		if p, appErr := f.auth.Authenticate(ctx, bearer(key)); appErr != nil || p.KeyID != keyID {
			t.Fatalf("cached personal status %q = %+v %v, want refetch from PG -> active", status, p, appErr)
		}
	}
}
