package auth_test

import (
	"context"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/internal/apikey"
	"github.com/poorCode/sass-platform/backend/internal/ids"
)

// Re-accepting an invitation reactivates a removed Membership, which restores
// the member's Personal API Key (ADR-0023: membership removal fails auth
// without revoking the key). The positive cache entry may hold the old
// inactive state (or an entry refilled while removed), so accepting the
// invitation must delete the user's personal key auth-cache entries.
func TestAcceptInvite_ReactivatingMembershipInvalidatesPersonalKeyAuthCache(t *testing.T) {
	t.Parallel()
	f := seedIdentity(t)
	ctx := context.Background()

	// f.user is an owner in orgID and viewer in org2 (seedIdentity). Make the
	// org2 membership removed and seed a personal key bound to an org2 project.
	if _, err := f.db.Exec(`INSERT INTO projects (id, org_id, name, status) VALUES ('prj_org2', $1, 'p', 'active')`, f.org2); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(`UPDATE memberships SET status = 'removed', deleted_at = $1 WHERE user_id = $2 AND org_id = $3`, f.clk.Now(), f.user, f.org2); err != nil {
		t.Fatal(err)
	}
	_, hash, last4 := apikey.Generate()
	if _, err := f.db.Exec(`INSERT INTO personal_api_keys (key_id, org_id, user_id, project_id, key_hash, last4, status)
		VALUES ($1, $2, $3, 'prj_org2', $4, $5, 'active')`, "pky_"+ids.Real("x"), f.org2, f.user, hash, last4); err != nil {
		t.Fatal(err)
	}
	cacheKey := apikey.AuthCacheKey(hash)
	if err := f.rds.SetexCtx(ctx, cacheKey, `{"key_id":"stale","key_kind":"personal","user_id":"`+f.user+`","membership_status":"removed","status":"active","user_status":"active"}`, 60); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = f.rds.DelCtx(context.Background(), cacheKey) })

	plain := seedInvitation(t, f, f.email, "viewer", "pending", f.clk.Now().Add(7*24*time.Hour))
	out, err := f.svc.Login(ctx, auth.LoginInput{Email: f.email, Password: f.pw, IP: f.ip})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := f.svc.Authenticate(ctx, out.Session.Token)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AcceptInvite(ctx, auth.AcceptInviteInput{Token: plain, ExistingSession: sess}); err != nil {
		t.Fatalf("AcceptInvite: %v", err)
	}
	exists, err := f.rds.ExistsCtx(ctx, cacheKey)
	if err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Error("re-accepted membership did not invalidate the personal key auth-cache entry")
	}
	// Membership is active again.
	var status string
	if err := f.db.QueryRow(`SELECT status FROM memberships WHERE user_id = $1 AND org_id = $2`, f.user, f.org2).Scan(&status); err != nil || status != "active" {
		t.Fatalf("membership status = %q (%v), want active", status, err)
	}
}
