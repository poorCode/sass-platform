package org_test

import (
	"context"
	"strings"
	"testing"

	"github.com/poorCode/sass-platform/backend/console-api/internal/org"
	"github.com/poorCode/sass-platform/backend/internal/apikey"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
)

// seedPersonalKey primes the caller's personal key auth-cache entry. The
// gateway auth decision for a personal key depends on Membership status, so
// RemoveMember and LeaveOrg must delete it immediately (ADR-0023,
// data-plane-gateway §2, console-identity §6).
func (f *fixture) seedPersonalKey(userID, projectID string) string {
	f.t.Helper()
	_, hash, last4 := apikey.Generate()
	f.mustExec(`INSERT INTO personal_api_keys (key_id, org_id, user_id, project_id, key_hash, last4, status)
		VALUES ($1, $2, $3, $4, $5, $6, 'active')`, "pky_"+strings.ToLower(userID), testOrgID, userID, projectID, hash, last4)
	rds := dbtest.Redis(f.t)
	if err := rds.SetexCtx(context.Background(), apikey.AuthCacheKey(hash), "cached", 60); err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { _, _ = rds.DelCtx(context.Background(), apikey.AuthCacheKey(hash)) })
	return hash
}

func personalCacheExists(t *testing.T, hash string) bool {
	t.Helper()
	ok, err := dbtest.Redis(t).ExistsCtx(context.Background(), apikey.AuthCacheKey(hash))
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func (f *fixture) addPersonalProject() string {
	f.t.Helper()
	f.mustExec(`INSERT INTO projects (id, org_id, name, status) VALUES ('prj_personal', $1, 'personal', 'active')`, testOrgID)
	return "prj_personal"
}

// T-PQ-01: removing a member or leaving the org deletes the member's personal
// key auth-cache entry immediately; other members' entries stay.
func TestMemberRemovalAndLeaveInvalidatePersonalKeyAuthCache(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	projectID := f.addPersonalProject()
	adminID := f.addMember("mem_admin", "admin-"+f.suffix+"@example.com", rbac.RoleAdmin)
	devID := f.addMember("mem_dev", "dev-"+f.suffix+"@example.com", rbac.RoleDeveloper)
	viewerID := f.addMember("mem_viewer", "viewer-"+f.suffix+"@example.com", rbac.RoleViewer)
	devHash := f.seedPersonalKey(devID, projectID)
	viewerHash := f.seedPersonalKey(viewerID, projectID)
	ctx := context.Background()

	// Remove dev: dev's personal key cache entry is deleted, viewer's stays.
	if err := f.svc.RemoveMember(ctx, f.sess(adminID, rbac.RoleAdmin), org.RemoveMemberInput{MemberID: "mem_dev", Password: testPW}); err != nil {
		t.Fatalf("RemoveMember: %v", err)
	}
	if personalCacheExists(t, devHash) {
		t.Error("removed member's personal key auth-cache entry survived")
	}
	if !personalCacheExists(t, viewerHash) {
		t.Error("unrelated member's personal key cache entry was deleted")
	}

	// Leave: viewer leaves; their personal key cache entry is deleted.
	if err := f.svc.LeaveOrg(ctx, f.sess(viewerID, rbac.RoleViewer), org.LeaveOrgInput{}); err != nil {
		t.Fatalf("LeaveOrg: %v", err)
	}
	if personalCacheExists(t, viewerHash) {
		t.Error("leaving member's personal key auth-cache entry survived")
	}
}

// A failed removal (wrong password / last owner) must not delete cache entries.
func TestRemoveMemberFailureKeepsPersonalKeyAuthCache(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	projectID := f.addPersonalProject()
	devID := f.addMember("mem_dev", "dev-"+f.suffix+"@example.com", rbac.RoleDeveloper)
	devHash := f.seedPersonalKey(devID, projectID)
	err := f.svc.RemoveMember(context.Background(), f.sess(ownerUserID, rbac.RoleOwner), org.RemoveMemberInput{MemberID: "mem_dev", Password: "wrong-password-123"})
	wantAppErr(t, err, 401, "invalid_credentials")
	if !personalCacheExists(t, devHash) {
		t.Error("failed RemoveMember deleted the personal key auth-cache entry")
	}
}
