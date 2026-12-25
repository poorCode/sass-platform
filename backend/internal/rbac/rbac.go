// Package rbac implements the console control-plane RBAC matrix
// (docs/api/console-api.md §3): the four organization roles (Owner, Admin,
// Developer, Viewer), the permissions each role holds, and the request role
// context used by the RBAC middleware.
//
// Permissions are evaluated against the live membership role loaded from the
// database on every request (never a session snapshot), so a role change or
// membership removal takes effect immediately (docs/api/console-api.md §3,
// §7). Unknown roles and unknown permissions are denied (fail closed).
package rbac

import (
	"context"
)

// Role names (memberships.role CHECK constraint).
const (
	RoleOwner     = "owner"
	RoleAdmin     = "admin"
	RoleDeveloper = "developer"
	RoleViewer    = "viewer"
)

// Permission is an operation family from the RBAC matrix
// (docs/api/console-api.md §3).
type Permission string

const (
	// Read covers reading org / members / projects / key metadata / quota /
	// usage / call records / models / docs (all roles).
	Read Permission = "read"
	// APIKeyWrite covers all API Key write operations: create, rename,
	// disable, enable, rotate, revoke (Owner/Admin/Developer).
	APIKeyWrite Permission = "api_key.write"
	// ProjectManage covers project create / rename / archive / restore /
	// delete (Owner/Admin).
	ProjectManage Permission = "project.manage"
	// MemberManage covers invitation create/resend/revoke, member removal
	// and changing a non-Owner member's role (Owner/Admin).
	MemberManage Permission = "member.manage"
	// OrgManage covers renaming the organization (Owner/Admin).
	OrgManage Permission = "org.manage"
	// OwnerManage covers granting or revoking the Owner role, including
	// owner transfer (Owner only).
	OwnerManage Permission = "owner.manage"
	// AuditRead covers viewing audit events (Owner/Admin).
	AuditRead Permission = "audit.read"
	// SelfManage covers changing one's own password, leaving the current org
	// and switching orgs (all roles).
	SelfManage Permission = "self.manage"
)

var (
	roles = []string{RoleOwner, RoleAdmin, RoleDeveloper, RoleViewer}

	allPermissions = []Permission{
		Read, APIKeyWrite, ProjectManage, MemberManage, OrgManage, OwnerManage, AuditRead, SelfManage,
	}

	// matrix maps each permission to the roles that hold it
	// (docs/api/console-api.md §3, verbatim row by row).
	matrix = map[Permission]map[string]bool{
		Read:          {RoleOwner: true, RoleAdmin: true, RoleDeveloper: true, RoleViewer: true},
		APIKeyWrite:   {RoleOwner: true, RoleAdmin: true, RoleDeveloper: true},
		ProjectManage: {RoleOwner: true, RoleAdmin: true},
		MemberManage:  {RoleOwner: true, RoleAdmin: true},
		OrgManage:     {RoleOwner: true, RoleAdmin: true},
		OwnerManage:   {RoleOwner: true},
		AuditRead:     {RoleOwner: true, RoleAdmin: true},
		SelfManage:    {RoleOwner: true, RoleAdmin: true, RoleDeveloper: true, RoleViewer: true},
	}

	// lastLoginRoles are the roles allowed to see last_login_at in
	// GET /members (docs/operations/audit-and-privacy.md §2).
	lastLoginRoles = map[string]bool{RoleOwner: true, RoleAdmin: true}
)

// Roles returns the four organization roles in canonical order.
func Roles() []string {
	out := make([]string, len(roles))
	copy(out, roles)
	return out
}

// IsValidRole reports whether role is one of the four organization roles.
func IsValidRole(role string) bool {
	for _, r := range roles {
		if r == role {
			return true
		}
	}
	return false
}

// Permissions returns all permission families in the RBAC matrix.
func Permissions() []Permission {
	out := make([]Permission, len(allPermissions))
	copy(out, allPermissions)
	return out
}

// Can reports whether role holds permission. Unknown roles and permissions
// are denied.
func Can(role string, perm Permission) bool {
	allowed, ok := matrix[perm]
	if !ok {
		return false
	}
	return allowed[role]
}

// CanSeeLastLogin reports whether role may see last_login_at in GET /members
// (Owner/Admin only; Developer/Viewer get the field omitted).
func CanSeeLastLogin(role string) bool { return lastLoginRoles[role] }

// roleCtxKey is the context key for the live membership role.
type roleCtxKey struct{}

// WithRole stores the live membership role in ctx (set by the auth
// middleware after re-reading the membership from the database).
func WithRole(ctx context.Context, role string) context.Context {
	return context.WithValue(ctx, roleCtxKey{}, role)
}

// RoleFromContext returns the live role stored in ctx, or "" when absent.
func RoleFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	r, _ := ctx.Value(roleCtxKey{}).(string)
	return r
}
