package ops_test

import (
	"context"
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/apikey"
)

// T-PQ-01: disabling a user makes their Personal API Keys fail auth
// (invalid_api_key) immediately, so the ops write path must delete the
// personal key auth-cache entries across all their orgs; enabling flushes
// again so the keys recover immediately. Non-revoked and revoked rows are
// flushed (negative/positive cache entries alike).
func TestUsers_DisableEnableInvalidatesPersonalKeyAuthCache(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	// Seed a personal key (active) + a revoked one for the fixture user in
	// the fixture org/project, plus an active key in another org.
	if _, err := f.db.Exec(`INSERT INTO organizations (id, name, status) VALUES ('org_pk_other', 'Other', 'active')`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(`INSERT INTO projects (id, org_id, name, status) VALUES ('prj_pk_other', 'org_pk_other', 'p', 'active')`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ('mem_pk_other', $1, 'org_pk_other', 'viewer', 'active')`, f.userID); err != nil {
		t.Fatal(err)
	}
	hashes := []string{
		apikey.Hash("sk-personal-other-" + f.suffix),
		apikey.Hash("sk-personal-active-" + f.suffix),
		apikey.Hash("sk-personal-revoked-" + f.suffix),
	}
	rows := []struct{ keyID, orgID, projectID, hash, status string }{
		{"pky_other", "org_pk_other", "prj_pk_other", hashes[0], "active"},
		{"pky_active", f.orgID, f.prjID, hashes[1], "active"},
		{"pky_revoked", f.orgID, f.prjID, hashes[2], "revoked"},
	}
	for _, r := range rows {
		if _, err := f.db.Exec(`INSERT INTO personal_api_keys (key_id, org_id, user_id, project_id, key_hash, last4, status)
			VALUES ($1, $2, $3, $4, $5, 'abcd', $6)`, r.keyID, r.orgID, f.userID, r.projectID, r.hash, r.status); err != nil {
			t.Fatal(err)
		}
	}
	prime := func() {
		for _, h := range hashes {
			if err := f.rds.SetexCtx(ctx, apikey.AuthCacheKey(h), "cached", 60); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _, _ = f.rds.DelCtx(context.Background(), apikey.AuthCacheKey(h)) })
		}
	}
	allGone := func(when string) {
		t.Helper()
		for _, h := range hashes {
			if ok, err := f.rds.ExistsCtx(ctx, apikey.AuthCacheKey(h)); err != nil || ok {
				t.Errorf("personal key auth cache %s survived %s (exists=%v err=%v)", h[:12], when, ok, err)
			}
		}
	}

	prime()
	if _, err := f.svc.DisableUser(ctx, f.actor, f.userID); err != nil {
		t.Fatalf("DisableUser: %v", err)
	}
	allGone("disable")

	prime()
	if _, err := f.svc.EnableUser(ctx, f.actor, f.userID); err != nil {
		t.Fatalf("EnableUser: %v", err)
	}
	allGone("enable")
}
