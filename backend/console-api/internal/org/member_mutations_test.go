package org_test

import (
	"context"
	"testing"

	"github.com/poorCode/sass-platform/backend/console-api/internal/org"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
)

func TestPatchMember_RoleChangeByOwnerAndAdminAndAudit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	adminID := f.addMember("mem_admin", "admin-"+f.suffix+"@example.com", rbac.RoleAdmin)
	devID := f.addMember("mem_dev", "dev-"+f.suffix+"@example.com", rbac.RoleDeveloper)
	ctx := context.Background()

	// Owner changes developer -> viewer (non-owner target, no password needed).
	got, err := f.svc.PatchMember(ctx, f.sess(ownerUserID, rbac.RoleOwner), org.PatchMemberInput{
		MemberID: "mem_dev", Role: rbac.RoleViewer, IP: "203.0.113.10", UserAgent: "ua-1",
	})
	if err != nil {
		t.Fatalf("PatchMember: %v", err)
	}
	if got.ID != "mem_dev" || got.UserID != devID || got.Role != rbac.RoleViewer || got.Status != "active" || got.Email != "dev-"+f.suffix+"@example.com" {
		t.Fatalf("member = %+v", got)
	}
	ev := f.lastAudit(testOrgID, "member.role_changed")
	if ev.Actor != ownerUserID || ev.TargetType != "member" || ev.TargetID != "mem_dev" || ev.IP != "203.0.113.10" {
		t.Fatalf("audit = %+v", ev)
	}
	if ev.Before["role"] != "developer" || ev.Before["status"] != "active" || ev.After["role"] != "viewer" || ev.After["status"] != "active" {
		t.Fatalf("audit before/after = %+v / %+v", ev.Before, ev.After)
	}
	if len(ev.Before) != 2 || len(ev.After) != 2 {
		t.Fatalf("audit keys = %v / %v", ev.Before, ev.After)
	}

	// Admin changes viewer -> developer (non-owner target).
	got, err = f.svc.PatchMember(ctx, f.sess(adminID, rbac.RoleAdmin), org.PatchMemberInput{
		MemberID: "mem_dev", Role: rbac.RoleDeveloper,
	})
	if err != nil || got.Role != rbac.RoleDeveloper {
		t.Fatalf("admin PatchMember = %+v, %v", got, err)
	}
}

func TestPatchMember_DeveloperAndViewerForbidden(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	devID := f.addMember("mem_dev", "dev-"+f.suffix+"@example.com", rbac.RoleDeveloper)
	viewerID := f.addMember("mem_viewer", "viewer-"+f.suffix+"@example.com", rbac.RoleViewer)
	f.addMember("mem_target", "target-"+f.suffix+"@example.com", rbac.RoleDeveloper)
	ctx := context.Background()
	for _, tc := range []struct{ user, role string }{
		{devID, rbac.RoleDeveloper}, {viewerID, rbac.RoleViewer},
	} {
		_, err := f.svc.PatchMember(ctx, f.sess(tc.user, tc.role), org.PatchMemberInput{MemberID: "mem_target", Role: rbac.RoleAdmin})
		wantAppErr(t, err, 403, "forbidden")
	}
}

// Owner role grant/revoke is Owner-only: an Admin cannot change an Owner's
// role or promote anyone to Owner.
func TestPatchMember_OwnerRoleOnlyByOwner(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	adminID := f.addMember("mem_admin", "admin-"+f.suffix+"@example.com", rbac.RoleAdmin)
	f.addMember("mem_dev", "dev-"+f.suffix+"@example.com", rbac.RoleDeveloper)
	ctx := context.Background()
	admin := f.sess(adminID, rbac.RoleAdmin)

	// Admin cannot change another owner's role (target is the only owner).
	_, err := f.svc.PatchMember(ctx, admin, org.PatchMemberInput{MemberID: ownerMemID, Role: rbac.RoleAdmin, Password: testPW})
	wantAppErr(t, err, 403, "forbidden")
	// Admin cannot promote a developer to Owner.
	_, err = f.svc.PatchMember(ctx, admin, org.PatchMemberInput{MemberID: "mem_dev", Role: rbac.RoleOwner})
	wantAppErr(t, err, 403, "forbidden")
	// Admin cannot "change" an owner's role to owner either (still touches owner).
	_, err = f.svc.PatchMember(ctx, admin, org.PatchMemberInput{MemberID: ownerMemID, Role: rbac.RoleOwner})
	wantAppErr(t, err, 403, "forbidden")

	// Owner promotes the developer to Owner.
	got, err := f.svc.PatchMember(ctx, f.sess(ownerUserID, rbac.RoleOwner), org.PatchMemberInput{MemberID: "mem_dev", Role: rbac.RoleOwner})
	if err != nil || got.Role != rbac.RoleOwner {
		t.Fatalf("owner promote = %+v, %v", got, err)
	}
	// Owner demotes the other owner (2 active owners -> 1 remains), with password.
	got, err = f.svc.PatchMember(ctx, f.sess(ownerUserID, rbac.RoleOwner), org.PatchMemberInput{
		MemberID: "mem_dev", Role: rbac.RoleViewer, Password: testPW,
	})
	if err != nil || got.Role != rbac.RoleViewer {
		t.Fatalf("owner demote = %+v, %v", got, err)
	}
	f.lastAudit(testOrgID, "member.role_changed")
}

func TestPatchMember_DemoteOwnerNeedsPassword(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.addMember("mem_owner2", "owner2-"+f.suffix+"@example.com", rbac.RoleOwner)
	ctx := context.Background()
	sess := f.sess(ownerUserID, rbac.RoleOwner)

	// Missing password: 400 validation_failed param password.
	_, err := f.svc.PatchMember(ctx, sess, org.PatchMemberInput{MemberID: "mem_owner2", Role: rbac.RoleAdmin})
	e := wantAppErr(t, err, 400, "validation_failed")
	if e.Param == nil || *e.Param != "password" {
		t.Fatalf("param = %v, want password", e.Param)
	}
	// Wrong password: 401 invalid_credentials.
	_, err = f.svc.PatchMember(ctx, sess, org.PatchMemberInput{MemberID: "mem_owner2", Role: rbac.RoleAdmin, Password: "wrong-password-123"})
	wantAppErr(t, err, 401, "invalid_credentials")
	// Membership unchanged, no audit.
	var role string
	if err := f.db.QueryRow(`SELECT role FROM memberships WHERE mem_id = 'mem_owner2'`).Scan(&role); err != nil || role != rbac.RoleOwner {
		t.Fatalf("role = %q (err %v), want owner", role, err)
	}
	if len(f.auditRows(testOrgID)) != 0 {
		t.Fatal("failed demote wrote audit")
	}
	// Correct password demotes.
	got, err := f.svc.PatchMember(ctx, sess, org.PatchMemberInput{MemberID: "mem_owner2", Role: rbac.RoleAdmin, Password: testPW})
	if err != nil || got.Role != rbac.RoleAdmin {
		t.Fatalf("demote with password = %+v, %v", got, err)
	}
}

func TestPatchMember_LastOwnerRejected(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	// Only the seeded owner is active. Demoting self -> 409 last_owner.
	_, err := f.svc.PatchMember(ctx, f.sess(ownerUserID, rbac.RoleOwner), org.PatchMemberInput{
		MemberID: ownerMemID, Role: rbac.RoleAdmin, Password: testPW,
	})
	wantAppErr(t, err, 409, "last_owner")
	// Role unchanged.
	var role string
	if err := f.db.QueryRow(`SELECT role FROM memberships WHERE mem_id = $1`, ownerMemID).Scan(&role); err != nil || role != rbac.RoleOwner {
		t.Fatalf("role = %q (err %v), want owner", role, err)
	}
	// A removed owner does not count as an active owner: two removed owners
	// plus the single active owner still blocks demotion.
	for _, u := range []string{"usr_ro1", "usr_ro2"} {
		f.addUser(u, u+"-"+f.suffix+"@example.com", testPW, nil)
		f.mustExec(`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ($1, $2, $3, 'owner', 'removed')`, "mem_"+u, u, testOrgID)
	}
	_, err = f.svc.PatchMember(ctx, f.sess(ownerUserID, rbac.RoleOwner), org.PatchMemberInput{
		MemberID: ownerMemID, Role: rbac.RoleViewer, Password: testPW,
	})
	wantAppErr(t, err, 409, "last_owner")
}

func TestPatchMember_ValidationAndNotFound(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.addMember("mem_dev", "dev-"+f.suffix+"@example.com", rbac.RoleDeveloper)
	// Second org must not be reachable: cross-org member id -> 404.
	otherUser := "usr_other"
	f.addUser(otherUser, "other-"+f.suffix+"@example.com", testPW, nil)
	f.addMembership("mem_other", otherUser, otherOrgID, rbac.RoleOwner)
	ctx := context.Background()
	sess := f.sess(ownerUserID, rbac.RoleOwner)

	_, err := f.svc.PatchMember(ctx, sess, org.PatchMemberInput{MemberID: "mem_other", Role: rbac.RoleAdmin})
	wantAppErr(t, err, 404, "not_found")
	_, err = f.svc.PatchMember(ctx, sess, org.PatchMemberInput{MemberID: "mem_missing", Role: rbac.RoleAdmin})
	wantAppErr(t, err, 404, "not_found")
	_, err = f.svc.PatchMember(ctx, sess, org.PatchMemberInput{MemberID: "mem_dev", Role: "superuser"})
	e := wantAppErr(t, err, 400, "validation_failed")
	if e.Param == nil || *e.Param != "role" {
		t.Fatalf("param = %v, want role", e.Param)
	}
	// Removed member is not a member -> 404.
	f.mustExec(`UPDATE memberships SET status = 'removed', deleted_at = now() WHERE mem_id = 'mem_dev'`)
	_, err = f.svc.PatchMember(ctx, sess, org.PatchMemberInput{MemberID: "mem_dev", Role: rbac.RoleAdmin})
	wantAppErr(t, err, 404, "not_found")
}

func TestRemoveMember_ByOwnerAndAdminWithPassword(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	adminID := f.addMember("mem_admin", "admin-"+f.suffix+"@example.com", rbac.RoleAdmin)
	f.addMember("mem_dev", "dev-"+f.suffix+"@example.com", rbac.RoleDeveloper)
	ctx := context.Background()

	// Wrong password: 401 invalid_credentials, membership intact.
	err := f.svc.RemoveMember(ctx, f.sess(adminID, rbac.RoleAdmin), org.RemoveMemberInput{
		MemberID: "mem_dev", Password: "wrong-password-123",
	})
	wantAppErr(t, err, 401, "invalid_credentials")
	var status string
	if err := f.db.QueryRow(`SELECT status FROM memberships WHERE mem_id = 'mem_dev'`).Scan(&status); err != nil || status != "active" {
		t.Fatalf("status = %q (err %v), want active", status, err)
	}
	if len(f.auditRows(testOrgID)) != 0 {
		t.Fatal("failed remove wrote audit")
	}

	// Admin removes a developer with the correct password.
	err = f.svc.RemoveMember(ctx, f.sess(adminID, rbac.RoleAdmin), org.RemoveMemberInput{
		MemberID: "mem_dev", Password: testPW, IP: "203.0.113.11", UserAgent: "ua-2",
	})
	if err != nil {
		t.Fatalf("RemoveMember: %v", err)
	}
	var mstatus string
	var deletedAt *string
	if err := f.db.QueryRow(`SELECT status, deleted_at::text FROM memberships WHERE mem_id = 'mem_dev'`).Scan(&mstatus, &deletedAt); err != nil {
		t.Fatal(err)
	}
	if mstatus != "removed" || deletedAt == nil {
		t.Fatalf("membership status=%q deleted_at=%v", mstatus, deletedAt)
	}
	ev := f.lastAudit(testOrgID, "member.removed")
	if ev.Actor != adminID || ev.TargetType != "member" || ev.TargetID != "mem_dev" || ev.IP != "203.0.113.11" {
		t.Fatalf("audit = %+v", ev)
	}
	if ev.Before["role"] != "developer" || ev.Before["status"] != "active" || ev.After["role"] != "developer" || ev.After["status"] != "removed" {
		t.Fatalf("audit before/after = %+v / %+v", ev.Before, ev.After)
	}
	// Removing again (now removed) -> 404.
	err = f.svc.RemoveMember(ctx, f.sess(adminID, rbac.RoleAdmin), org.RemoveMemberInput{MemberID: "mem_dev", Password: testPW})
	wantAppErr(t, err, 404, "not_found")
}

func TestRemoveMember_OwnerTargetsAreOwnerOnlyAndLastOwnerProtected(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	adminID := f.addMember("mem_admin", "admin-"+f.suffix+"@example.com", rbac.RoleAdmin)
	f.addMember("mem_owner2", "owner2-"+f.suffix+"@example.com", rbac.RoleOwner)
	ctx := context.Background()

	// Admin cannot remove an owner.
	err := f.svc.RemoveMember(ctx, f.sess(adminID, rbac.RoleAdmin), org.RemoveMemberInput{MemberID: "mem_owner2", Password: testPW})
	wantAppErr(t, err, 403, "forbidden")
	// Admin cannot remove the single/any owner (same gate).
	err = f.svc.RemoveMember(ctx, f.sess(adminID, rbac.RoleAdmin), org.RemoveMemberInput{MemberID: ownerMemID, Password: testPW})
	wantAppErr(t, err, 403, "forbidden")

	// Owner removes the other owner (two active owners -> one remains) with password.
	err = f.svc.RemoveMember(ctx, f.sess(ownerUserID, rbac.RoleOwner), org.RemoveMemberInput{
		MemberID: "mem_owner2", Password: testPW,
	})
	if err != nil {
		t.Fatalf("owner removes second owner: %v", err)
	}
	ev := f.lastAudit(testOrgID, "member.removed")
	if ev.Before["role"] != "owner" || ev.After["role"] != "owner" || ev.After["status"] != "removed" {
		t.Fatalf("audit = %+v", ev)
	}
	// Now only one active owner remains: removing them is last_owner.
	err = f.svc.RemoveMember(ctx, f.sess(ownerUserID, rbac.RoleOwner), org.RemoveMemberInput{MemberID: ownerMemID, Password: testPW})
	wantAppErr(t, err, 409, "last_owner")

	// Developer/viewer cannot remove others (403), even themselves via DELETE
	// (uses MemberManage).
	devID := f.addMember("mem_dev", "dev-"+f.suffix+"@example.com", rbac.RoleDeveloper)
	err = f.svc.RemoveMember(ctx, f.sess(devID, rbac.RoleDeveloper), org.RemoveMemberInput{MemberID: "mem_dev", Password: testPW})
	wantAppErr(t, err, 403, "forbidden")
}

func TestRemoveMember_CrossOrgNotFound(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	otherUser := "usr_other"
	f.addUser(otherUser, "other-"+f.suffix+"@example.com", testPW, nil)
	f.addMembership("mem_other", otherUser, otherOrgID, rbac.RoleAdmin)
	err := f.svc.RemoveMember(context.Background(), f.sess(ownerUserID, rbac.RoleOwner), org.RemoveMemberInput{MemberID: "mem_other", Password: testPW})
	wantAppErr(t, err, 404, "not_found")
}

func TestLeaveOrg_AnyRoleLeavesAndAudits(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	devID := f.addMember("mem_dev", "dev-"+f.suffix+"@example.com", rbac.RoleDeveloper)
	if err := f.svc.LeaveOrg(context.Background(), f.sess(devID, rbac.RoleDeveloper), org.LeaveOrgInput{IP: "203.0.113.12", UserAgent: "ua-3"}); err != nil {
		t.Fatalf("LeaveOrg: %v", err)
	}
	var status string
	if err := f.db.QueryRow(`SELECT status FROM memberships WHERE mem_id = 'mem_dev'`).Scan(&status); err != nil || status != "removed" {
		t.Fatalf("status = %q (err %v), want removed", status, err)
	}
	ev := f.lastAudit(testOrgID, "member.left")
	if ev.Actor != devID || ev.TargetType != "member" || ev.TargetID != "mem_dev" || ev.IP != "203.0.113.12" {
		t.Fatalf("audit = %+v", ev)
	}
	if ev.Before["role"] != "developer" || ev.Before["status"] != "active" || ev.After["role"] != "developer" || ev.After["status"] != "removed" {
		t.Fatalf("audit before/after = %+v / %+v", ev.Before, ev.After)
	}
	// Leaving again -> no active membership -> 403 forbidden.
	err := f.svc.LeaveOrg(context.Background(), f.sess(devID, rbac.RoleDeveloper), org.LeaveOrgInput{})
	wantAppErr(t, err, 403, "forbidden")
}

func TestLeaveOrg_LastOwnerRejected(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	err := f.svc.LeaveOrg(context.Background(), f.sess(ownerUserID, rbac.RoleOwner), org.LeaveOrgInput{})
	wantAppErr(t, err, 409, "last_owner")
	var status string
	if err := f.db.QueryRow(`SELECT status FROM memberships WHERE mem_id = $1`, ownerMemID).Scan(&status); err != nil || status != "active" {
		t.Fatalf("status = %q (err %v), want active", status, err)
	}
	if len(f.auditRows(testOrgID)) != 0 {
		t.Fatal("rejected leave wrote audit")
	}
	// With a second active owner, the first may leave.
	f.addMember("mem_owner2", "owner2-"+f.suffix+"@example.com", rbac.RoleOwner)
	if err := f.svc.LeaveOrg(context.Background(), f.sess(ownerUserID, rbac.RoleOwner), org.LeaveOrgInput{}); err != nil {
		t.Fatalf("leave with second owner: %v", err)
	}
}
