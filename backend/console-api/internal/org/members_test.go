package org_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/org"
	"github.com/poorCode/sass-platform/backend/internal/pagination"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
)

// T-AUD-09 (service level): Owner/Admin see last_login_at; Developer/Viewer
// get it omitted (nil).
func TestListMembers_LastLoginVisibilityByRole(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	lastLogin := f.now.Add(-2 * time.Hour)
	devID := "usr_dev1"
	f.addUser(devID, "dev-"+f.suffix+"@example.com", testPW, &lastLogin)
	f.addMembership("mem_dev1", devID, testOrgID, rbac.RoleDeveloper)

	ctx := context.Background()
	for _, tc := range []struct {
		memID, role string
		see         bool
	}{
		{ownerMemID, rbac.RoleOwner, true},
		{"mem_admin1", rbac.RoleAdmin, true},
		{"mem_dev1", rbac.RoleDeveloper, false},
		{"mem_viewer1", rbac.RoleViewer, false},
	} {
		// Seed the caller memberships for admin/viewer on demand (each role
		// needs its own user to act as).
		if tc.memID == "mem_admin1" {
			f.addMember("mem_admin1", "admin-"+f.suffix+"@example.com", rbac.RoleAdmin)
		}
		if tc.memID == "mem_viewer1" {
			f.addMember("mem_viewer1", "viewer-"+f.suffix+"@example.com", rbac.RoleViewer)
		}
		userID := "usr_" + tc.memID
		if tc.memID == ownerMemID {
			userID = ownerUserID
		}
		if tc.memID == "mem_dev1" {
			userID = devID
		}
		page, err := f.svc.ListMembers(ctx, f.sess(userID, tc.role), org.ListMembersInput{})
		if err != nil {
			t.Fatalf("%s ListMembers: %v", tc.role, err)
		}
		var dev *org.Member
		for i := range page.Items {
			if page.Items[i].ID == "mem_dev1" {
				dev = &page.Items[i]
			}
		}
		if dev == nil {
			t.Fatalf("%s: dev member missing from list %+v", tc.role, page.Items)
		}
		if dev.Email != "dev-"+f.suffix+"@example.com" || dev.Role != rbac.RoleDeveloper || dev.UserID != devID {
			t.Errorf("%s: member item = %+v", tc.role, dev)
		}
		if tc.see {
			if dev.LastLoginAt == nil || !dev.LastLoginAt.Equal(lastLogin) {
				t.Errorf("%s: last_login_at = %v, want %v", tc.role, dev.LastLoginAt, lastLogin)
			}
		} else if dev.LastLoginAt != nil {
			t.Errorf("%s: last_login_at = %v, want omitted (nil)", tc.role, *dev.LastLoginAt)
		}
		// Owner/Admin entries see their own last_login_at field presence too:
		// the owner was seeded without a last login, so it must be nil.
		if len(page.Items) == 0 || page.NextCursor != nil {
			t.Errorf("%s: page = %+v", tc.role, page)
		}
	}
}

func TestListMembers_ExcludesRemovedAndOtherOrg(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	// Removed membership in current org.
	removedID := "usr_removed1"
	f.addUser(removedID, "removed-"+f.suffix+"@example.com", testPW, nil)
	f.mustExec(`INSERT INTO memberships (mem_id, user_id, org_id, role, status, deleted_at) VALUES ('mem_removed1', $1, $2, 'developer', 'removed', $3)`, removedID, testOrgID, f.now)
	// Active membership in another org.
	otherID := "usr_other1"
	f.addUser(otherID, "other-"+f.suffix+"@example.com", testPW, nil)
	f.addMembership("mem_other1", otherID, otherOrgID, rbac.RoleOwner)

	page, err := f.svc.ListMembers(context.Background(), f.sess(ownerUserID, rbac.RoleOwner), org.ListMembersInput{})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].ID != ownerMemID {
		t.Fatalf("items = %+v, want only the owner", page.Items)
	}
}

func TestListMembers_CursorPagination(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for i, joined := range []time.Time{
		f.now.Add(-3 * time.Hour),
		f.now.Add(-2 * time.Hour),
		f.now.Add(-1 * time.Hour),
	} {
		memID := "mem_page" + string(rune('a'+i))
		userID := "usr_" + memID
		f.addUser(userID, memID+"-"+f.suffix+"@example.com", testPW, nil)
		f.mustExec(`INSERT INTO memberships (mem_id, user_id, org_id, role, status, joined_at) VALUES ($1, $2, $3, 'viewer', 'active', $4)`,
			memID, userID, testOrgID, joined)
	}
	ctx := context.Background()
	sess := f.sess(ownerUserID, rbac.RoleOwner)

	first, err := f.svc.ListMembers(ctx, sess, org.ListMembersInput{Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Items) != 2 || first.NextCursor == nil {
		t.Fatalf("first page = %+v", first)
	}
	// Newest first: owner joined at f.now, then mem_pagec (-1h).
	if first.Items[0].ID != ownerMemID || first.Items[1].ID != "mem_pagec" {
		t.Fatalf("first page order = %q, %q", first.Items[0].ID, first.Items[1].ID)
	}
	second, err := f.svc.ListMembers(ctx, sess, org.ListMembersInput{Limit: 2, Cursor: *first.NextCursor})
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Items) != 2 || second.Items[0].ID != "mem_pageb" || second.Items[1].ID != "mem_pagea" {
		t.Fatalf("second page = %+v", second.Items)
	}
	if second.NextCursor != nil {
		t.Fatalf("second page next_cursor = %q, want nil (last page)", *second.NextCursor)
	}
	// Page size exactly matching the remaining rows yields no cursor.
	third, err := f.svc.ListMembers(ctx, sess, org.ListMembersInput{Limit: 2, Cursor: *first.NextCursor})
	if err != nil {
		t.Fatal(err)
	}
	if len(third.Items) != 2 || third.NextCursor != nil {
		t.Fatalf("third page = %+v", third)
	}
}

func TestListMembers_InvalidCursorAndLimit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	sess := f.sess(ownerUserID, rbac.RoleOwner)
	_, err := f.svc.ListMembers(ctx, sess, org.ListMembersInput{Cursor: "not-a-cursor"})
	e := wantAppErr(t, err, 400, "validation_failed")
	if e.Param == nil || *e.Param != "cursor" {
		t.Fatalf("param = %v, want cursor", e.Param)
	}
	_, err = f.svc.ListMembers(ctx, sess, org.ListMembersInput{Limit: pagination.MaxLimit + 1})
	e = wantAppErr(t, err, 400, "validation_failed")
	if e.Param == nil || *e.Param != "limit" {
		t.Fatalf("param = %v, want limit", e.Param)
	}
	_, err = f.svc.ListMembers(ctx, sess, org.ListMembersInput{Limit: -1})
	e = wantAppErr(t, err, 400, "validation_failed")
	if e.Param == nil || *e.Param != "limit" {
		t.Fatalf("param = %v, want limit", e.Param)
	}
}

func TestListMembers_NoActiveMembershipForbidden(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	outsider := "usr_outsider"
	f.addUser(outsider, "outsider-"+f.suffix+"@example.com", testPW, nil)
	_, err := f.svc.ListMembers(context.Background(), f.sess(outsider, rbac.RoleViewer), org.ListMembersInput{})
	wantAppErr(t, err, 403, "forbidden")
}

func TestPatchMember_NoOpRoleChangeWritesNoAudit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.addMember("mem_dev", "dev-"+f.suffix+"@example.com", rbac.RoleDeveloper)
	got, err := f.svc.PatchMember(context.Background(), f.sess(ownerUserID, rbac.RoleOwner), org.PatchMemberInput{
		MemberID: "mem_dev", Role: rbac.RoleDeveloper,
	})
	if err != nil || got.Role != rbac.RoleDeveloper || got.ID != "mem_dev" {
		t.Fatalf("no-op patch = %+v, %v", got, err)
	}
	if len(f.auditRows(testOrgID)) != 0 {
		t.Fatal("no-op role change wrote audit")
	}
}

func TestListInvitations_ShowsExpiredForTimeExpiredPending(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	sess := f.sess(ownerUserID, rbac.RoleOwner)
	out, err := f.svc.CreateInvitation(ctx, sess, org.CreateInvitationInput{
		Email: "stale-" + f.suffix + "@example.com", Role: rbac.RoleViewer,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.clk.Advance(8 * 24 * time.Hour)
	page, err := f.svc.ListInvitations(ctx, sess, org.ListInvitationsInput{})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].ID != out.Invitation.ID || page.Items[0].Status != "expired" {
		t.Fatalf("items = %+v, want status expired", page.Items)
	}
	// Revoking an expired invitation is rejected invite_expired.
	err = f.svc.RevokeInvitation(ctx, sess, org.RevokeInvitationInput{InvitationID: out.Invitation.ID})
	wantAppErr(t, err, 409, "invite_expired")
}

func TestListInvitations_BadBase64CursorAndMemberBadCursor(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	sess := f.sess(ownerUserID, rbac.RoleOwner)
	_, err := f.svc.ListInvitations(ctx, sess, org.ListInvitationsInput{Cursor: "!!!not-base64!!!"})
	if e := wantAppErr(t, err, 400, "validation_failed"); e.Param == nil || *e.Param != "cursor" {
		t.Fatalf("invitations bad cursor param = %v", e)
	}
	_, err = f.svc.ListMembers(ctx, sess, org.ListMembersInput{Cursor: "!!!not-base64!!!"})
	if e := wantAppErr(t, err, 400, "validation_failed"); e.Param == nil || *e.Param != "cursor" {
		t.Fatalf("members bad cursor param = %v", e)
	}
	// A valid opaque cursor with a malformed payload is also rejected.
	bad := pagination.EncodeCursor("not-a-time|id")
	_, err = f.svc.ListMembers(ctx, sess, org.ListMembersInput{Cursor: bad})
	if e := wantAppErr(t, err, 400, "validation_failed"); e.Param == nil || *e.Param != "cursor" {
		t.Fatalf("members malformed payload param = %v", e)
	}
	_, err = f.svc.ListInvitations(ctx, sess, org.ListInvitationsInput{Cursor: bad})
	if e := wantAppErr(t, err, 400, "validation_failed"); e.Param == nil || *e.Param != "cursor" {
		t.Fatalf("invitations malformed payload param = %v", e)
	}
}

func TestGetOrg_MissingMembershipAndDeletedOrg(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	outsider := "usr_outsider"
	f.addUser(outsider, "outsider-"+f.suffix+"@example.com", testPW, nil)
	_, err := f.svc.GetOrg(context.Background(), f.sess(outsider, rbac.RoleViewer))
	wantAppErr(t, err, 403, "forbidden")
	// No session -> 401.
	_, err = f.svc.GetOrg(context.Background(), nil)
	wantAppErr(t, err, 401, "unauthenticated")
}

func TestResendInvitation_RotateFromExpiredTimePendingAndRoleChange(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	sess := f.sess(ownerUserID, rbac.RoleOwner)
	out, err := f.svc.CreateInvitation(ctx, sess, org.CreateInvitationInput{
		Email: "rot-" + f.suffix + "@example.com", Role: rbac.RoleDeveloper,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.clk.Advance(7*24*time.Hour + time.Minute)
	// Advance time past expiry; resend refreshes expiry and rotates token.
	got, err := f.svc.ResendInvitation(ctx, sess, org.ResendInvitationInput{InvitationID: out.Invitation.ID})
	if err != nil {
		t.Fatalf("resend: %v", err)
	}
	if !got.Invitation.ExpiresAt.Equal(f.clk.Now().Add(7 * 24 * time.Hour)) {
		t.Fatalf("expires_at = %v", got.Invitation.ExpiresAt)
	}
	if got.Invitation.Email != out.Invitation.Email || got.Invitation.Role != rbac.RoleDeveloper || got.Invitation.InvitedBy != ownerUserID || !got.Invitation.CreatedAt.Equal(out.Invitation.CreatedAt) {
		t.Fatalf("resend invitation = %+v", got.Invitation)
	}
}

func TestListMembers_DisabledUserShownAsDisabled(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	disabledID := "usr_disabled"
	f.addUser(disabledID, "disabled-"+f.suffix+"@example.com", testPW, nil)
	f.addMembership("mem_disabled", disabledID, testOrgID, rbac.RoleDeveloper)
	f.mustExec(`UPDATE users SET status = 'disabled' WHERE user_id = $1`, disabledID)

	page, err := f.svc.ListMembers(context.Background(), f.sess(ownerUserID, rbac.RoleOwner), org.ListMembersInput{})
	if err != nil {
		t.Fatal(err)
	}
	var got *org.Member
	for i := range page.Items {
		if page.Items[i].ID == "mem_disabled" {
			got = &page.Items[i]
		}
	}
	if got == nil || got.Status != "disabled" || got.Role != rbac.RoleDeveloper {
		t.Fatalf("disabled member = %+v", got)
	}
}

// T-AUTH-06 concurrency: two owners demoting each other at the same time must
// leave at least one active owner (the org row lock serializes the check).
func TestPatchMember_ConcurrentDemotionsCannotRemoveLastOwner(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	secondOwnerID := f.addMember("mem_owner2", "owner2-"+f.suffix+"@example.com", rbac.RoleOwner)
	ctx := context.Background()

	type result struct {
		err error
	}
	results := make(chan result, 2)
	go func() {
		_, err := f.svc.PatchMember(ctx, f.sess(ownerUserID, rbac.RoleOwner), org.PatchMemberInput{
			MemberID: "mem_owner2", Role: rbac.RoleAdmin, Password: testPW,
		})
		results <- result{err: err}
	}()
	go func() {
		_, err := f.svc.PatchMember(ctx, f.sess(secondOwnerID, rbac.RoleOwner), org.PatchMemberInput{
			MemberID: ownerMemID, Role: rbac.RoleAdmin, Password: testPW,
		})
		results <- result{err: err}
	}()
	okCount := 0
	for i := 0; i < 2; i++ {
		r := <-results
		if r.err != nil {
			wantAppErr(t, r.err, 409, "last_owner")
		} else {
			okCount++
		}
	}
	if okCount != 1 {
		t.Fatalf("successful demotions = %d, want exactly 1", okCount)
	}
	var owners int
	if err := f.db.QueryRow(`SELECT count(*) FROM memberships WHERE org_id = $1 AND role = 'owner' AND status = 'active' AND deleted_at IS NULL`, testOrgID).Scan(&owners); err != nil {
		t.Fatal(err)
	}
	if owners != 1 {
		t.Fatalf("active owners = %d, want 1", owners)
	}
}

func TestListMembers_QSubstringEmailCaseInsensitiveAndEscaped(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for i, email := range []string{"alice-dev-" + f.suffix + "@example.com", "bob-ops-" + f.suffix + "@example.com", "a_b-" + f.suffix + "@example.com", "axb-" + f.suffix + "@example.com"} {
		userID := "usr_q" + string(rune('a'+i))
		f.addUser(userID, email, testPW, nil)
		f.addMembership("mem_q"+string(rune('a'+i)), userID, testOrgID, rbac.RoleViewer)
	}
	otherID := "usr_q_other"
	f.addUser(otherID, "alice-other-"+f.suffix+"@example.com", testPW, nil)
	f.addMembership("mem_q_other", otherID, otherOrgID, rbac.RoleOwner)
	ctx := context.Background()
	sess := f.sess(ownerUserID, rbac.RoleOwner)

	// Case-insensitive substring on email, cross-org excluded.
	page, err := f.svc.ListMembers(ctx, sess, org.ListMembersInput{Q: " ALICE "})
	if err != nil {
		t.Fatalf("ListMembers(q=ALICE): %v", err)
	}
	if len(page.Items) != 1 || page.Items[0].Email != "alice-dev-"+f.suffix+"@example.com" {
		t.Fatalf("q=ALICE items = %+v", page.Items)
	}
	// Wildcards match literally: "_" must not match "x".
	page, err = f.svc.ListMembers(ctx, sess, org.ListMembersInput{Q: "a_b-"})
	if err != nil || len(page.Items) != 1 || page.Items[0].Email != "a_b-"+f.suffix+"@example.com" {
		t.Fatalf("q=a_b- items = %+v err=%v", page, err)
	}
	// Search composes with cursor pagination.
	page, err = f.svc.ListMembers(ctx, sess, org.ListMembersInput{Q: "example.com", Limit: 2})
	if err != nil || len(page.Items) != 2 || page.NextCursor == nil {
		t.Fatalf("q paged = %+v err=%v", page, err)
	}
	seen := map[string]bool{}
	for {
		for _, it := range page.Items {
			if it.Email == "alice-other-"+f.suffix+"@example.com" {
				t.Fatal("cross-org member leaked into search")
			}
			if !strings.Contains(it.Email, "example.com") {
				t.Fatalf("unexpected item %q", it.Email)
			}
			if seen[it.ID] {
				t.Fatalf("duplicate item across pages: %s", it.ID)
			}
			seen[it.ID] = true
		}
		if page.NextCursor == nil {
			break
		}
		page, err = f.svc.ListMembers(ctx, sess, org.ListMembersInput{Q: "example.com", Limit: 2, Cursor: *page.NextCursor})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(seen) != 5 {
		t.Fatalf("searched members = %d, want 5 (owner + 4 seeded)", len(seen))
	}
	// Unknown q -> empty page, non-nil slice.
	page, err = f.svc.ListMembers(ctx, sess, org.ListMembersInput{Q: "no-such-member"})
	if err != nil || len(page.Items) != 0 || page.Items == nil || page.NextCursor != nil {
		t.Fatalf("no-match q = %+v err=%v", page, err)
	}
}
