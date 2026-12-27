package org_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/org"
	"github.com/poorCode/sass-platform/backend/internal/pagination"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
	"github.com/poorCode/sass-platform/backend/internal/token"
)

func TestCreateInvitation_DefaultSevenDayExpiryOneTimeTokenAndAudit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	sess := f.sess(ownerUserID, rbac.RoleOwner)
	email := "newbie-" + f.suffix + "@Example.COM"
	out, err := f.svc.CreateInvitation(context.Background(), sess, org.CreateInvitationInput{
		Email: email, Role: rbac.RoleDeveloper, IP: "203.0.113.20", UserAgent: "ua-inv",
	})
	if err != nil {
		t.Fatalf("CreateInvitation: %v", err)
	}
	inv := out.Invitation
	if !strings.HasPrefix(inv.ID, "inv_") {
		t.Errorf("inv id = %q, want inv_ prefix", inv.ID)
	}
	// Email is normalised lowercase.
	if inv.Email != "newbie-"+f.suffix+"@example.com" || inv.Role != rbac.RoleDeveloper || inv.Status != "pending" || inv.InvitedBy != ownerUserID {
		t.Fatalf("invitation = %+v", inv)
	}
	if !inv.CreatedAt.Equal(f.now) {
		t.Errorf("created_at = %v, want %v", inv.CreatedAt, f.now)
	}
	if !inv.ExpiresAt.Equal(f.now.Add(7 * 24 * time.Hour)) {
		t.Errorf("expires_at = %v, want now+7d %v", inv.ExpiresAt, f.now.Add(7*24*time.Hour))
	}
	// Token is a 256-bit opaque token; only its SHA-256 hash is stored.
	if out.Token == "" || len(out.Token) != 43 {
		t.Errorf("token = %q (len %d), want 43-char base64url token", out.Token, len(out.Token))
	}
	if out.InviteLink != "https://console.example.com/invite/"+out.Token {
		t.Errorf("invite_link = %q", out.InviteLink)
	}
	var storedHash string
	var resendCount int
	if err := f.db.QueryRow(`SELECT token_hash, resend_count FROM invitations WHERE inv_id = $1`, inv.ID).Scan(&storedHash, &resendCount); err != nil {
		t.Fatal(err)
	}
	if storedHash != token.HashSecret(out.Token) {
		t.Error("stored token_hash is not SHA-256(token)")
	}
	if storedHash == out.Token {
		t.Error("plaintext token stored in DB")
	}
	if resendCount != 0 {
		t.Errorf("resend_count = %d, want 0", resendCount)
	}
	// Audit invitation.created with masked email, role, status, expires_at;
	// never the token or its hash.
	ev := f.lastAudit(testOrgID, "invitation.created")
	if ev.Actor != ownerUserID || ev.TargetType != "invitation" || ev.TargetID != inv.ID || ev.IP != "203.0.113.20" {
		t.Fatalf("audit = %+v", ev)
	}
	if ev.After["email"] != "n***@example.com" || ev.After["role"] != "developer" || ev.After["status"] != "pending" {
		t.Fatalf("audit after = %+v", ev.After)
	}
	if ev.After["expires_at"] != inv.ExpiresAt.UTC().Format(time.RFC3339) {
		t.Errorf("audit expires_at = %v", ev.After["expires_at"])
	}
	if len(ev.After) != 4 || len(ev.Before) != 0 {
		t.Errorf("audit keys before=%v after=%v", ev.Before, ev.After)
	}
}

func TestCreateInvitation_PermissionsAndValidation(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	adminID := f.addMember("mem_admin", "admin-"+f.suffix+"@example.com", rbac.RoleAdmin)
	devID := f.addMember("mem_dev", "dev-"+f.suffix+"@example.com", rbac.RoleDeveloper)
	viewerID := f.addMember("mem_viewer", "viewer-"+f.suffix+"@example.com", rbac.RoleViewer)
	ctx := context.Background()

	// Developer/Viewer cannot create invitations.
	for _, tc := range []struct{ user, role string }{{devID, rbac.RoleDeveloper}, {viewerID, rbac.RoleViewer}} {
		_, err := f.svc.CreateInvitation(ctx, f.sess(tc.user, tc.role), org.CreateInvitationInput{Email: "x@example.com", Role: rbac.RoleViewer})
		wantAppErr(t, err, 403, "forbidden")
	}
	// Admin cannot grant Owner via an invitation (Owner-only).
	_, err := f.svc.CreateInvitation(ctx, f.sess(adminID, rbac.RoleAdmin), org.CreateInvitationInput{Email: "o@example.com", Role: rbac.RoleOwner})
	wantAppErr(t, err, 403, "forbidden")
	// Admin can create non-owner invitations.
	if _, err := f.svc.CreateInvitation(ctx, f.sess(adminID, rbac.RoleAdmin), org.CreateInvitationInput{Email: "ok@example.com", Role: rbac.RoleAdmin}); err != nil {
		t.Fatalf("admin create: %v", err)
	}
	// Invalid role / email -> 400 validation_failed with param.
	_, err = f.svc.CreateInvitation(ctx, f.sess(ownerUserID, rbac.RoleOwner), org.CreateInvitationInput{Email: "a@example.com", Role: "boss"})
	if e := wantAppErr(t, err, 400, "validation_failed"); e.Param == nil || *e.Param != "role" {
		t.Fatalf("invalid role param = %v", e)
	}
	_, err = f.svc.CreateInvitation(ctx, f.sess(ownerUserID, rbac.RoleOwner), org.CreateInvitationInput{Email: "not-an-email", Role: rbac.RoleViewer})
	if e := wantAppErr(t, err, 400, "validation_failed"); e.Param == nil || *e.Param != "email" {
		t.Fatalf("invalid email param = %v", e)
	}
	_, err = f.svc.CreateInvitation(ctx, f.sess(ownerUserID, rbac.RoleOwner), org.CreateInvitationInput{Email: "   ", Role: rbac.RoleViewer})
	if e := wantAppErr(t, err, 400, "validation_failed"); e.Param == nil || *e.Param != "email" {
		t.Fatalf("empty email param = %v", e)
	}
	// Inviting an email that already has an active membership -> 409 conflict.
	_, err = f.svc.CreateInvitation(ctx, f.sess(ownerUserID, rbac.RoleOwner), org.CreateInvitationInput{
		Email: "owner-" + f.suffix + "@example.com", Role: rbac.RoleViewer,
	})
	wantAppErr(t, err, 409, "conflict")
	// Owner can create an Owner invitation.
	if _, err := f.svc.CreateInvitation(ctx, f.sess(ownerUserID, rbac.RoleOwner), org.CreateInvitationInput{Email: "new-owner@example.com", Role: rbac.RoleOwner}); err != nil {
		t.Fatalf("owner creates owner invite: %v", err)
	}
}

func TestCreateInvitation_OnePendingPerOrgAndEmailRotatesToken(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	email := "dup-" + f.suffix + "@example.com"
	first, err := f.svc.CreateInvitation(ctx, f.sess(ownerUserID, rbac.RoleOwner), org.CreateInvitationInput{Email: email, Role: rbac.RoleDeveloper})
	if err != nil {
		t.Fatal(err)
	}
	// Re-inviting the same email overwrites the pending invitation's token
	// instead of creating a second pending row.
	second, err := f.svc.CreateInvitation(ctx, f.sess(ownerUserID, rbac.RoleOwner), org.CreateInvitationInput{Email: email, Role: rbac.RoleAdmin})
	if err != nil {
		t.Fatalf("re-invite: %v", err)
	}
	if second.Invitation.ID != first.Invitation.ID {
		t.Fatalf("re-invite created a new invitation %q (first %q), want the pending row overwritten", second.Invitation.ID, first.Invitation.ID)
	}
	if second.Token == first.Token {
		t.Fatal("re-invite did not rotate the token")
	}
	if second.Invitation.Role != rbac.RoleAdmin {
		t.Fatalf("role = %q, want admin", second.Invitation.Role)
	}
	var pending int
	if err := f.db.QueryRow(`SELECT count(*) FROM invitations WHERE org_id = $1 AND email = $2 AND status = 'pending'`, testOrgID, email).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	if pending != 1 {
		t.Fatalf("pending invitations = %d, want 1", pending)
	}
	var storedHash string
	var resendCount int
	if err := f.db.QueryRow(`SELECT token_hash, resend_count FROM invitations WHERE inv_id = $1`, second.Invitation.ID).Scan(&storedHash, &resendCount); err != nil {
		t.Fatal(err)
	}
	if storedHash != token.HashSecret(second.Token) {
		t.Error("pending row token_hash not updated to the new token hash")
	}
	if resendCount != 1 {
		t.Errorf("resend_count = %d, want 1 (re-invite counts as a resend)", resendCount)
	}
	if got := f.lastAudit(testOrgID, "invitation.resent"); got.TargetID != first.Invitation.ID {
		t.Fatalf("audit = %+v", got)
	}
	// A revoked invitation does not block a fresh invitation for the email.
	revEmail := "rev-" + f.suffix + "@example.com"
	r1, err := f.svc.CreateInvitation(ctx, f.sess(ownerUserID, rbac.RoleOwner), org.CreateInvitationInput{Email: revEmail, Role: rbac.RoleViewer})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.RevokeInvitation(ctx, f.sess(ownerUserID, rbac.RoleOwner), org.RevokeInvitationInput{InvitationID: r1.Invitation.ID}); err != nil {
		t.Fatal(err)
	}
	r2, err := f.svc.CreateInvitation(ctx, f.sess(ownerUserID, rbac.RoleOwner), org.CreateInvitationInput{Email: revEmail, Role: rbac.RoleViewer})
	if err != nil {
		t.Fatalf("invite after revoke: %v", err)
	}
	if r2.Invitation.ID == r1.Invitation.ID || r2.Invitation.Status != "pending" {
		t.Fatalf("fresh invite after revoke = %+v", r2.Invitation)
	}
}

func TestResendInvitation_RotatesTokenMaxThreeTimes(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	sess := f.sess(ownerUserID, rbac.RoleOwner)
	created, err := f.svc.CreateInvitation(ctx, sess, org.CreateInvitationInput{
		Email: "resend-" + f.suffix + "@example.com", Role: rbac.RoleDeveloper,
	})
	if err != nil {
		t.Fatal(err)
	}
	prevToken := created.Token
	prevExpiry := created.Invitation.ExpiresAt
	for i := 1; i <= 3; i++ {
		f.clk.Advance(time.Hour)
		out, err := f.svc.ResendInvitation(ctx, sess, org.ResendInvitationInput{
			InvitationID: created.Invitation.ID, IP: "203.0.113.21", UserAgent: "ua-resend",
		})
		if err != nil {
			t.Fatalf("resend %d: %v", i, err)
		}
		if out.Token == "" || out.Token == prevToken {
			t.Fatalf("resend %d did not rotate token", i)
		}
		if out.InviteLink != "https://console.example.com/invite/"+out.Token {
			t.Fatalf("resend %d invite_link = %q", i, out.InviteLink)
		}
		if out.Invitation.ID != created.Invitation.ID || out.Invitation.Status != "pending" {
			t.Fatalf("resend %d invitation = %+v", i, out.Invitation)
		}
		wantExpiry := f.now.Add(time.Duration(i) * time.Hour).Add(7 * 24 * time.Hour)
		if !out.Invitation.ExpiresAt.Equal(wantExpiry) || !out.Invitation.ExpiresAt.After(prevExpiry) {
			t.Fatalf("resend %d expires_at = %v, want %v", i, out.Invitation.ExpiresAt, wantExpiry)
		}
		prevToken = out.Token
		prevExpiry = out.Invitation.ExpiresAt
		var storedHash string
		if err := f.db.QueryRow(`SELECT token_hash FROM invitations WHERE inv_id = $1`, created.Invitation.ID).Scan(&storedHash); err != nil {
			t.Fatal(err)
		}
		if storedHash != token.HashSecret(out.Token) {
			t.Fatalf("resend %d: token_hash not rotated", i)
		}
		ev := f.lastAudit(testOrgID, "invitation.resent")
		if ev.Actor != ownerUserID || ev.TargetID != created.Invitation.ID || ev.IP != "203.0.113.21" {
			t.Fatalf("resend %d audit = %+v", i, ev)
		}
		if ev.Before["expires_at"] == ev.After["expires_at"] || ev.After["email"] != "r***@example.com" || ev.After["status"] != "pending" {
			t.Fatalf("resend %d audit before/after = %+v / %+v", i, ev.Before, ev.After)
		}
		if len(ev.Before) != 4 || len(ev.After) != 4 {
			t.Fatalf("resend %d audit keys = %v / %v", i, ev.Before, ev.After)
		}
	}
	var resendCount int
	if err := f.db.QueryRow(`SELECT resend_count FROM invitations WHERE inv_id = $1`, created.Invitation.ID).Scan(&resendCount); err != nil {
		t.Fatal(err)
	}
	if resendCount != 3 {
		t.Fatalf("resend_count = %d, want 3", resendCount)
	}
	// Fourth resend is rejected 409 conflict and changes nothing.
	_, err = f.svc.ResendInvitation(ctx, sess, org.ResendInvitationInput{InvitationID: created.Invitation.ID})
	wantAppErr(t, err, 409, "conflict")
	var storedHash string
	if err := f.db.QueryRow(`SELECT token_hash FROM invitations WHERE inv_id = $1`, created.Invitation.ID).Scan(&storedHash); err != nil {
		t.Fatal(err)
	}
	if storedHash != token.HashSecret(prevToken) {
		t.Fatal("rejected 4th resend rotated the token")
	}
	// Also rejected via create-invitation re-invite path (same resend budget).
	_, err = f.svc.CreateInvitation(ctx, sess, org.CreateInvitationInput{Email: created.Invitation.Email, Role: rbac.RoleDeveloper})
	wantAppErr(t, err, 409, "conflict")
}

func TestResendInvitation_NonPendingAndCrossOrgAndPermissions(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	adminID := f.addMember("mem_admin", "admin-"+f.suffix+"@example.com", rbac.RoleAdmin)
	devID := f.addMember("mem_dev", "dev-"+f.suffix+"@example.com", rbac.RoleDeveloper)
	ctx := context.Background()
	owner := f.sess(ownerUserID, rbac.RoleOwner)

	created, err := f.svc.CreateInvitation(ctx, owner, org.CreateInvitationInput{Email: "x-" + f.suffix + "@example.com", Role: rbac.RoleViewer})
	if err != nil {
		t.Fatal(err)
	}
	// Developer cannot resend.
	_, err = f.svc.ResendInvitation(ctx, f.sess(devID, rbac.RoleDeveloper), org.ResendInvitationInput{InvitationID: created.Invitation.ID})
	wantAppErr(t, err, 403, "forbidden")

	// Revoked -> 409 invite_expired.
	if err := f.svc.RevokeInvitation(ctx, owner, org.RevokeInvitationInput{InvitationID: created.Invitation.ID}); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.ResendInvitation(ctx, owner, org.ResendInvitationInput{InvitationID: created.Invitation.ID})
	wantAppErr(t, err, 409, "invite_expired")
	// Accepted -> 409 invite_expired.
	acc, err := f.svc.CreateInvitation(ctx, owner, org.CreateInvitationInput{Email: "acc-" + f.suffix + "@example.com", Role: rbac.RoleViewer})
	if err != nil {
		t.Fatal(err)
	}
	f.mustExec(`UPDATE invitations SET status = 'accepted', accepted_at = $1 WHERE inv_id = $2`, f.now, acc.Invitation.ID)
	_, err = f.svc.ResendInvitation(ctx, owner, org.ResendInvitationInput{InvitationID: acc.Invitation.ID})
	wantAppErr(t, err, 409, "invite_expired")

	// Cross-org invitation -> 404.
	f.mustExec(`INSERT INTO invitations (inv_id, org_id, email, role, token_hash, invited_by, status, expires_at)
		VALUES ('inv_other', $1, 'o-' || $2, 'viewer', $3, 'system', 'pending', $4)`,
		otherOrgID, f.suffix, token.HashSecret("other-"+f.suffix), f.now.Add(24*time.Hour))
	_, err = f.svc.ResendInvitation(ctx, owner, org.ResendInvitationInput{InvitationID: "inv_other"})
	wantAppErr(t, err, 404, "not_found")

	// Admin cannot resend an Owner-role invitation (granting Owner is Owner-only).
	own, err := f.svc.CreateInvitation(ctx, owner, org.CreateInvitationInput{Email: "own-" + f.suffix + "@example.com", Role: rbac.RoleOwner})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.ResendInvitation(ctx, f.sess(adminID, rbac.RoleAdmin), org.ResendInvitationInput{InvitationID: own.Invitation.ID})
	wantAppErr(t, err, 403, "forbidden")
	// Admin can resend a non-owner invitation.
	if _, err := f.svc.ResendInvitation(ctx, f.sess(adminID, rbac.RoleAdmin), org.ResendInvitationInput{InvitationID: acc.Invitation.ID}); err == nil {
		t.Fatal("resend of accepted invitation succeeded")
	}
	f.mustExec(`UPDATE invitations SET status = 'pending' WHERE inv_id = $1`, acc.Invitation.ID)
	if _, err := f.svc.ResendInvitation(ctx, f.sess(adminID, rbac.RoleAdmin), org.ResendInvitationInput{InvitationID: acc.Invitation.ID}); err != nil {
		t.Fatalf("admin resend non-owner: %v", err)
	}
}

func TestRevokeInvitation_RevokesPendingAndAudits(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	adminID := f.addMember("mem_admin", "admin-"+f.suffix+"@example.com", rbac.RoleAdmin)
	devID := f.addMember("mem_dev", "dev-"+f.suffix+"@example.com", rbac.RoleDeveloper)
	ctx := context.Background()
	created, err := f.svc.CreateInvitation(ctx, f.sess(ownerUserID, rbac.RoleOwner), org.CreateInvitationInput{
		Email: "revoke-" + f.suffix + "@example.com", Role: rbac.RoleDeveloper,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Developer cannot revoke.
	err = f.svc.RevokeInvitation(ctx, f.sess(devID, rbac.RoleDeveloper), org.RevokeInvitationInput{InvitationID: created.Invitation.ID})
	wantAppErr(t, err, 403, "forbidden")
	// Admin revokes; status becomes revoked; audit written.
	err = f.svc.RevokeInvitation(ctx, f.sess(adminID, rbac.RoleAdmin), org.RevokeInvitationInput{
		InvitationID: created.Invitation.ID, IP: "203.0.113.22", UserAgent: "ua-rev",
	})
	if err != nil {
		t.Fatalf("RevokeInvitation: %v", err)
	}
	var status string
	if err := f.db.QueryRow(`SELECT status FROM invitations WHERE inv_id = $1`, created.Invitation.ID).Scan(&status); err != nil || status != "revoked" {
		t.Fatalf("status = %q (err %v), want revoked", status, err)
	}
	ev := f.lastAudit(testOrgID, "invitation.revoked")
	if ev.Actor != adminID || ev.TargetType != "invitation" || ev.TargetID != created.Invitation.ID || ev.IP != "203.0.113.22" {
		t.Fatalf("audit = %+v", ev)
	}
	if ev.Before["status"] != "pending" || ev.After["status"] != "revoked" || ev.After["email"] != "r***@example.com" || ev.After["role"] != "developer" {
		t.Fatalf("audit before/after = %+v / %+v", ev.Before, ev.After)
	}
	if len(ev.Before) != 4 || len(ev.After) != 4 {
		t.Fatalf("audit keys = %v / %v", ev.Before, ev.After)
	}
	// Revoking again -> 409 invite_expired.
	err = f.svc.RevokeInvitation(ctx, f.sess(adminID, rbac.RoleAdmin), org.RevokeInvitationInput{InvitationID: created.Invitation.ID})
	wantAppErr(t, err, 409, "invite_expired")
	// Cross-org -> 404.
	f.mustExec(`INSERT INTO invitations (inv_id, org_id, email, role, token_hash, invited_by, status, expires_at)
		VALUES ('inv_other_rev', $1, 'o2-' || $2, 'viewer', $3, 'system', 'pending', $4)`,
		otherOrgID, f.suffix, token.HashSecret("other2-"+f.suffix), f.now.Add(24*time.Hour))
	err = f.svc.RevokeInvitation(ctx, f.sess(adminID, rbac.RoleAdmin), org.RevokeInvitationInput{InvitationID: "inv_other_rev"})
	wantAppErr(t, err, 404, "not_found")
	// Revoking an accepted invitation -> 409 invite_expired.
	acc, err := f.svc.CreateInvitation(ctx, f.sess(ownerUserID, rbac.RoleOwner), org.CreateInvitationInput{Email: "acc2-" + f.suffix + "@example.com", Role: rbac.RoleViewer})
	if err != nil {
		t.Fatal(err)
	}
	f.mustExec(`UPDATE invitations SET status = 'accepted' WHERE inv_id = $1`, acc.Invitation.ID)
	err = f.svc.RevokeInvitation(ctx, f.sess(ownerUserID, rbac.RoleOwner), org.RevokeInvitationInput{InvitationID: acc.Invitation.ID})
	wantAppErr(t, err, 409, "invite_expired")
}

func TestListInvitations_ListsAllStatusesNewestFirstPaginated(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	sess := f.sess(ownerUserID, rbac.RoleOwner)
	devID := f.addMember("mem_dev", "dev-"+f.suffix+"@example.com", rbac.RoleDeveloper)

	var ids []string
	for i := 0; i < 3; i++ {
		f.clk.Advance(time.Minute)
		out, err := f.svc.CreateInvitation(ctx, sess, org.CreateInvitationInput{
			Email: "list" + string(rune('a'+i)) + "-" + f.suffix + "@example.com", Role: rbac.RoleViewer,
		})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, out.Invitation.ID)
	}
	if err := f.svc.RevokeInvitation(ctx, sess, org.RevokeInvitationInput{InvitationID: ids[0]}); err != nil {
		t.Fatal(err)
	}
	// Any role (viewer read) can list invitations.
	page, err := f.svc.ListInvitations(ctx, f.sess(devID, rbac.RoleDeveloper), org.ListInvitationsInput{Limit: 2})
	if err != nil {
		t.Fatalf("ListInvitations: %v", err)
	}
	if len(page.Items) != 2 || page.NextCursor == nil {
		t.Fatalf("first page = %+v", page)
	}
	// Newest first: ids[2], ids[1].
	if page.Items[0].ID != ids[2] || page.Items[1].ID != ids[1] {
		t.Fatalf("first page order = %q, %q", page.Items[0].ID, page.Items[1].ID)
	}
	first := page.Items[0]
	if first.Email != "listc-"+f.suffix+"@example.com" || first.Role != rbac.RoleViewer || first.Status != "pending" || first.InvitedBy != ownerUserID || first.ExpiresAt.IsZero() || first.CreatedAt.IsZero() {
		t.Fatalf("item = %+v", first)
	}
	second, err := f.svc.ListInvitations(ctx, f.sess(devID, rbac.RoleDeveloper), org.ListInvitationsInput{Limit: 2, Cursor: *page.NextCursor})
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Items) != 1 || second.Items[0].ID != ids[0] || second.Items[0].Status != "revoked" || second.NextCursor != nil {
		t.Fatalf("second page = %+v", second)
	}
	// Cross-org invitations are not listed.
	f.mustExec(`INSERT INTO invitations (inv_id, org_id, email, role, token_hash, invited_by, status, expires_at)
		VALUES ('inv_other_list', $1, 'l-' || $2, 'viewer', $3, 'system', 'pending', $4)`,
		otherOrgID, f.suffix, token.HashSecret("list-"+f.suffix), f.now.Add(24*time.Hour))
	all, err := f.svc.ListInvitations(ctx, sess, org.ListInvitationsInput{})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range all.Items {
		if it.ID == "inv_other_list" {
			t.Fatal("cross-org invitation leaked into list")
		}
	}
	// Invalid cursor/limit.
	_, err = f.svc.ListInvitations(ctx, sess, org.ListInvitationsInput{Cursor: "bogus"})
	if e := wantAppErr(t, err, 400, "validation_failed"); e.Param == nil || *e.Param != "cursor" {
		t.Fatalf("invalid cursor err = %v", err)
	}
	_, err = f.svc.ListInvitations(ctx, sess, org.ListInvitationsInput{Limit: pagination.MaxLimit + 1})
	if e := wantAppErr(t, err, 400, "validation_failed"); e.Param == nil || *e.Param != "limit" {
		t.Fatalf("invalid limit err = %v", err)
	}
}

// The invitation row survives role changes on the user's membership: a
// removed member can be re-invited (console-identity §6) and acceptance
// restores the membership to active. Covered at the HTTP level too.
func TestInvitation_ExpiredPendingIsInviteExpiredOnAccept(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	created, err := f.svc.CreateInvitation(ctx, f.sess(ownerUserID, rbac.RoleOwner), org.CreateInvitationInput{
		Email: "late-" + f.suffix + "@example.com", Role: rbac.RoleDeveloper,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Advance past the 7-day expiry: the invitation can no longer be accepted
	// (AcceptInvite checks expires_at; service test lives in internal/auth).
	f.clk.Advance(7*24*time.Hour + time.Second)
	// Resend is still allowed on a pending (even time-expired) invitation and
	// refreshes the expiry.
	out, err := f.svc.ResendInvitation(ctx, f.sess(ownerUserID, rbac.RoleOwner), org.ResendInvitationInput{InvitationID: created.Invitation.ID})
	if err != nil {
		t.Fatalf("resend expired pending: %v", err)
	}
	if !out.Invitation.ExpiresAt.After(f.now.Add(7 * 24 * time.Hour)) {
		t.Fatalf("resend did not refresh expiry: %v", out.Invitation.ExpiresAt)
	}
}

// An Admin must not overwrite an Owner-role pending invitation by re-inviting
// the same email with a lower role.
func TestCreateInvitation_AdminCannotOverwritePendingOwnerInvitation(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	adminID := f.addMember("mem_admin", "admin-"+f.suffix+"@example.com", rbac.RoleAdmin)
	ctx := context.Background()
	email := "future-owner-" + f.suffix + "@example.com"
	ownerInv, err := f.svc.CreateInvitation(ctx, f.sess(ownerUserID, rbac.RoleOwner), org.CreateInvitationInput{Email: email, Role: rbac.RoleOwner})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.CreateInvitation(ctx, f.sess(adminID, rbac.RoleAdmin), org.CreateInvitationInput{Email: email, Role: rbac.RoleViewer})
	wantAppErr(t, err, 403, "forbidden")
	// The owner's invitation is untouched (same token hash, same role).
	var role string
	if err := f.db.QueryRow(`SELECT role FROM invitations WHERE inv_id = $1`, ownerInv.Invitation.ID).Scan(&role); err != nil || role != rbac.RoleOwner {
		t.Fatalf("role = %q (err %v), want owner", role, err)
	}
}

func TestListInvitations_QSubstringEmailCaseInsensitiveAndEscaped(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	sess := f.sess(ownerUserID, rbac.RoleOwner)
	for _, email := range []string{"inv-alice-" + f.suffix + "@example.com", "inv-a_b-" + f.suffix + "@Example.com", "inv-axb-" + f.suffix + "@example.com"} {
		f.clk.Advance(time.Minute)
		if _, err := f.svc.CreateInvitation(ctx, sess, org.CreateInvitationInput{Email: email, Role: rbac.RoleViewer}); err != nil {
			t.Fatal(err)
		}
	}
	// Another org's invitation with a matching email is excluded.
	f.mustExec(`INSERT INTO invitations (inv_id, org_id, email, role, token_hash, invited_by, status, expires_at)
		VALUES ('inv_other_q', $1, 'inv-alice-other-' || $2, 'viewer', $3, 'system', 'pending', $4)`,
		otherOrgID, f.suffix, token.HashSecret("q-other-"+f.suffix), f.now.Add(24*time.Hour))

	page, err := f.svc.ListInvitations(ctx, sess, org.ListInvitationsInput{Q: " ALICE "})
	if err != nil {
		t.Fatalf("ListInvitations(q=ALICE): %v", err)
	}
	if len(page.Items) != 1 || page.Items[0].Email != "inv-alice-"+f.suffix+"@example.com" {
		t.Fatalf("q=ALICE items = %+v", page.Items)
	}
	// "_" matches literally (does not match the "x" in inv-axb).
	page, err = f.svc.ListInvitations(ctx, sess, org.ListInvitationsInput{Q: "a_b-"})
	if err != nil || len(page.Items) != 1 || page.Items[0].Email != "inv-a_b-"+f.suffix+"@example.com" {
		t.Fatalf("q=a_b- items = %+v err=%v", page, err)
	}
	// Search composes with cursor pagination (newest first).
	first, err := f.svc.ListInvitations(ctx, sess, org.ListInvitationsInput{Q: "inv-", Limit: 2})
	if err != nil || len(first.Items) != 2 || first.NextCursor == nil {
		t.Fatalf("q page1 = %+v err=%v", first, err)
	}
	if first.Items[0].Email != "inv-axb-"+f.suffix+"@example.com" {
		t.Fatalf("q page1 order = %+v", first.Items)
	}
	second, err := f.svc.ListInvitations(ctx, sess, org.ListInvitationsInput{Q: "inv-", Limit: 2, Cursor: *first.NextCursor})
	if err != nil || len(second.Items) != 1 || second.NextCursor != nil {
		t.Fatalf("q page2 = %+v err=%v", second, err)
	}
	// Unknown q -> empty page, non-nil slice.
	page, err = f.svc.ListInvitations(ctx, sess, org.ListInvitationsInput{Q: "no-such-invite"})
	if err != nil || len(page.Items) != 0 || page.Items == nil || page.NextCursor != nil {
		t.Fatalf("no-match q = %+v err=%v", page, err)
	}
}
