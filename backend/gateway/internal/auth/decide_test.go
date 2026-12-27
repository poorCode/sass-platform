package auth

import (
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/apikey"
)

// M4: decide evaluates personal keys as active -> revoked only: active is
// allowed, revoked -> api_key_revoked, anything else -> invalid_api_key; a
// personal entry never yields api_key_disabled or api_key_expired even if a
// stale cache entry carries ExpiresAt or another status. Project keys keep
// disabled / expired semantics unchanged.
func TestDecide_PersonalKeyLifecycleVsProjectKey(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	past := now.Add(-time.Hour)
	personal := func(status string, expires *time.Time) apikey.AuthCacheEntry {
		return apikey.AuthCacheEntry{
			KeyID: "pky_1", KeyKind: apikey.KeyKindPersonal, OrgID: "org_1", ProjectID: "prj_1",
			UserID: "usr_1", KeyStatus: status, ProjectStatus: "active", OrgStatus: "active",
			MembershipStatus: "active", UserStatus: "active", ExpiresAt: expires,
		}
	}
	project := func(status string, expires *time.Time) apikey.AuthCacheEntry {
		return apikey.AuthCacheEntry{
			KeyID: "key_1", KeyKind: apikey.KeyKindProject, OrgID: "org_1", ProjectID: "prj_1",
			KeyStatus: status, ProjectStatus: "active", OrgStatus: "active", ExpiresAt: expires,
		}
	}

	for _, tc := range []struct {
		name  string
		entry apikey.AuthCacheEntry
		code  string // "" = allowed
	}{
		{"personal active", personal("active", nil), ""},
		{"personal active ignores stale expires_at", personal("active", &past), ""},
		{"personal revoked", personal("revoked", nil), "api_key_revoked"},
		{"personal disabled -> invalid_api_key", personal("disabled", nil), "invalid_api_key"},
		{"personal unknown status -> invalid_api_key", personal("weird", nil), "invalid_api_key"},
		{"project active", project("active", nil), ""},
		{"project active ignores expires_at in future", project("active", timePtr(now.Add(time.Hour))), ""},
		{"project disabled", project("disabled", nil), "api_key_disabled"},
		{"project revoked", project("revoked", nil), "api_key_revoked"},
		{"project expired", project("active", &past), "api_key_expired"},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p, appErr := decide(tc.entry, now)
			if tc.code == "" {
				if appErr != nil {
					t.Fatalf("decide = %v, want allowed", appErr)
				}
				if tc.entry.IsPersonal() && (!p.Personal || p.UserID != "usr_1") {
					t.Fatalf("principal = %+v, want personal usr_1", p)
				}
				return
			}
			if appErr == nil || appErr.Code != tc.code {
				t.Fatalf("decide error = %v, want %s", appErr, tc.code)
			}
		})
	}
}

func timePtr(t time.Time) *time.Time { return &t }
