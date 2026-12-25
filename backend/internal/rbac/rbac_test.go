package rbac_test

import (
	"context"
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/rbac"
)

// T-ISO-04 (matrix): every row of docs/api/console-api.md §3 checked for all
// four roles.
func TestMatrix_FullRolePermissionTable(t *testing.T) {
	t.Parallel()
	cases := []struct {
		perm  rbac.Permission
		allow map[string]bool
	}{
		// Read org / members / projects / key metadata / quota / usage /
		// call records / models / docs.
		{rbac.Read, map[string]bool{"owner": true, "admin": true, "developer": true, "viewer": true}},
		// API Key write operations.
		{rbac.APIKeyWrite, map[string]bool{"owner": true, "admin": true, "developer": true, "viewer": false}},
		// Project create / rename / archive / restore / delete.
		{rbac.ProjectManage, map[string]bool{"owner": true, "admin": true, "developer": false, "viewer": false}},
		// Invitation create/resend/revoke; member remove; change non-Owner role.
		{rbac.MemberManage, map[string]bool{"owner": true, "admin": true, "developer": false, "viewer": false}},
		// Rename org.
		{rbac.OrgManage, map[string]bool{"owner": true, "admin": true, "developer": false, "viewer": false}},
		// Grant / revoke Owner role.
		{rbac.OwnerManage, map[string]bool{"owner": true, "admin": false, "developer": false, "viewer": false}},
		// View audit events.
		{rbac.AuditRead, map[string]bool{"owner": true, "admin": true, "developer": false, "viewer": false}},
		// Change own password / leave org / switch org.
		{rbac.SelfManage, map[string]bool{"owner": true, "admin": true, "developer": true, "viewer": true}},
	}
	if got := len(rbac.Permissions()); got != len(cases) {
		t.Fatalf("Permissions() has %d entries, matrix test covers %d (update one)", got, len(cases))
	}
	for _, tc := range cases {
		for _, role := range rbac.Roles() {
			want, ok := tc.allow[role]
			if !ok {
				t.Fatalf("test is missing role %q in case %q", role, tc.perm)
			}
			if got := rbac.Can(role, tc.perm); got != want {
				t.Errorf("Can(%q, %q) = %v, want %v", role, tc.perm, got, want)
			}
		}
	}
}

func TestCan_UnknownRoleOrPermissionIsDenied(t *testing.T) {
	t.Parallel()
	for _, p := range rbac.Permissions() {
		if rbac.Can("", p) {
			t.Errorf("Can(\"\", %q) = true, want false", p)
		}
		if rbac.Can("superuser", p) {
			t.Errorf("Can(superuser, %q) = true, want false", p)
		}
	}
	if rbac.Can(rbac.RoleOwner, rbac.Permission("unknown")) {
		t.Error("Can(owner, unknown) = true, want false")
	}
}

func TestRolesAndValidRole(t *testing.T) {
	t.Parallel()
	want := []string{rbac.RoleOwner, rbac.RoleAdmin, rbac.RoleDeveloper, rbac.RoleViewer}
	got := rbac.Roles()
	if len(got) != len(want) {
		t.Fatalf("Roles() = %v, want %v", got, want)
	}
	for i, r := range want {
		if got[i] != r {
			t.Errorf("Roles()[%d] = %q, want %q", i, got[i], r)
		}
		if !rbac.IsValidRole(r) {
			t.Errorf("IsValidRole(%q) = false", r)
		}
	}
	for _, bad := range []string{"", "Owner", "superuser", "member", " owner"} {
		if rbac.IsValidRole(bad) {
			t.Errorf("IsValidRole(%q) = true, want false", bad)
		}
	}
}

// audit-and-privacy §2: last_login_at is returned to Owner/Admin only.
func TestCanSeeLastLogin(t *testing.T) {
	t.Parallel()
	want := map[string]bool{"owner": true, "admin": true, "developer": false, "viewer": false}
	for _, role := range rbac.Roles() {
		if got := rbac.CanSeeLastLogin(role); got != want[role] {
			t.Errorf("CanSeeLastLogin(%q) = %v, want %v", role, got, want[role])
		}
	}
	if rbac.CanSeeLastLogin("") {
		t.Error("CanSeeLastLogin(\"\") = true, want false")
	}
}

func TestRoleContextRoundTrip(t *testing.T) {
	t.Parallel()
	if got := rbac.RoleFromContext(context.Background()); got != "" {
		t.Fatalf("RoleFromContext(empty) = %q, want \"\"", got)
	}
	ctx := rbac.WithRole(context.Background(), rbac.RoleAdmin)
	if got := rbac.RoleFromContext(ctx); got != rbac.RoleAdmin {
		t.Fatalf("RoleFromContext = %q, want admin", got)
	}
}
