package projects_test

import (
	"context"
	"testing"

	"github.com/poorCode/sass-platform/backend/console-api/internal/projects"
	"github.com/poorCode/sass-platform/backend/internal/apikey"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
)

// seedPersonalKey inserts an active Personal API Key bound to projectID for a
// viewer member and primes its gateway auth-cache entry. Returns the hash.
func (f *fixture) seedPersonalKey(keyID, projectID string) string {
	f.t.Helper()
	userID := "usr_" + keyID
	f.addUser(userID, userID+"-"+f.suffix+"@example.com", testPW)
	f.addMembership("mem_"+keyID, userID, testOrgID, rbac.RoleViewer)
	key, hash, last4 := apikey.Generate()
	_ = key
	f.mustExec(`INSERT INTO personal_api_keys (key_id, org_id, user_id, project_id, key_hash, last4, status, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, 'active', $7, $7)`,
		"pky_"+keyID, testOrgID, userID, projectID, hash, last4, f.now)
	f.primeAuthCache(hash)
	return hash
}

// T-PQ-01: archiving/restoring or deleting a project must invalidate the
// auth-cache entries of Personal API Keys bound to it (Project status is part
// of the personal key auth decision: archived -> 403 project_archived).
func TestArchiveUnarchiveDelete_InvalidateBoundPersonalKeyAuthCache(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.seedProject("prj_a", testOrgID, "alpha", "active", f.now)
	f.seedProject("prj_b", testOrgID, "beta", "active", f.now)
	hA := f.seedPersonalKey("pk_a", "prj_a")
	hB := f.seedPersonalKey("pk_b", "prj_b")

	if _, err := f.svc.ArchiveProject(ctx, f.sess(ownerUserID), projects.ArchiveInput{ID: "prj_a"}); err != nil {
		t.Fatalf("ArchiveProject: %v", err)
	}
	if f.cacheExists(hA) {
		t.Error("bound personal key auth-cache entry survived archive")
	}
	if !f.cacheExists(hB) {
		t.Error("unrelated personal key cache entry was deleted")
	}

	// Unarchive flushes entries re-populated while archived.
	f.primeAuthCache(hA)
	if _, err := f.svc.UnarchiveProject(ctx, f.sess(ownerUserID), projects.ArchiveInput{ID: "prj_a"}); err != nil {
		t.Fatalf("UnarchiveProject: %v", err)
	}
	if f.cacheExists(hA) {
		t.Error("bound personal key auth-cache entry survived unarchive")
	}

	// Delete flushes the bound personal key too.
	f.primeAuthCache(hA)
	if err := f.svc.DeleteProject(ctx, f.sess(ownerUserID), projects.DeleteInput{ID: "prj_a", Password: testPW}); err != nil {
		t.Fatalf("DeleteProject: %v", err)
	}
	if f.cacheExists(hA) {
		t.Error("bound personal key auth-cache entry survived delete")
	}
}
