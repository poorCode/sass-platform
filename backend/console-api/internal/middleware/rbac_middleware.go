package middleware

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"path"
	"strings"

	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
	"github.com/zeromicro/go-zero/core/logx"
)

// ErrNoActiveMembership is returned when the session's user has no active
// membership in the session's current org.
var ErrNoActiveMembership = errors.New("rbac: no active membership")

// routeKey identifies a console-api route by HTTP method and path pattern
// (path parameters written as ":name").
type routeKey struct {
	method  string
	pattern string
}

// routePermissions maps every protected /console/api route to the RBAC
// permission family that governs it (docs/api/console-api.md §3). Routes absent
// from this table are denied (fail closed) so a newly added endpoint cannot be
// exposed without an explicit permission decision.
var routePermissions = map[routeKey]rbac.Permission{
	// Session (authenticated); all roles may manage their own session.
	{http.MethodPost, "/console/api/auth/logout"}:          rbac.SelfManage,
	{http.MethodPost, "/console/api/auth/change-password"}: rbac.SelfManage,
	{http.MethodGet, "/console/api/session"}:               rbac.Read,
	{http.MethodPost, "/console/api/session/org"}:          rbac.SelfManage,
	// Organization / members / invitations.
	{http.MethodGet, "/console/api/org"}:            rbac.Read,
	{http.MethodPatch, "/console/api/org"}:          rbac.OrgManage,
	{http.MethodGet, "/console/api/members"}:        rbac.Read,
	{http.MethodPatch, "/console/api/members/:id"}:  rbac.MemberManage,
	{http.MethodDelete, "/console/api/members/:id"}: rbac.MemberManage,
	// Personal quota set (Owner/Admin only; docs/api/console-api.md §3).
	{http.MethodPatch, "/console/api/members/:id/personal-quota"}: rbac.MemberManage,
	{http.MethodPost, "/console/api/members/leave"}:               rbac.SelfManage,
	{http.MethodGet, "/console/api/invitations"}:                  rbac.Read,
	{http.MethodPost, "/console/api/invitations"}:                 rbac.MemberManage,
	{http.MethodPost, "/console/api/invitations/:id/resend"}:      rbac.MemberManage,
	{http.MethodDelete, "/console/api/invitations/:id"}:           rbac.MemberManage,
	// Projects.
	{http.MethodGet, "/console/api/projects"}:                rbac.Read,
	{http.MethodPost, "/console/api/projects"}:               rbac.ProjectManage,
	{http.MethodGet, "/console/api/projects/:id"}:            rbac.Read,
	{http.MethodPatch, "/console/api/projects/:id"}:          rbac.ProjectManage,
	{http.MethodPost, "/console/api/projects/:id/archive"}:   rbac.ProjectManage,
	{http.MethodPost, "/console/api/projects/:id/unarchive"}: rbac.ProjectManage,
	{http.MethodDelete, "/console/api/projects/:id"}:         rbac.ProjectManage,
	// API keys.
	{http.MethodGet, "/console/api/projects/:id/keys"}:  rbac.Read,
	{http.MethodPost, "/console/api/projects/:id/keys"}: rbac.APIKeyWrite,
	{http.MethodPatch, "/console/api/keys/:id"}:         rbac.APIKeyWrite,
	{http.MethodPost, "/console/api/keys/:id/disable"}:  rbac.APIKeyWrite,
	{http.MethodPost, "/console/api/keys/:id/enable"}:   rbac.APIKeyWrite,
	{http.MethodPost, "/console/api/keys/:id/rotate"}:   rbac.APIKeyWrite,
	{http.MethodDelete, "/console/api/keys/:id"}:        rbac.APIKeyWrite,
	{http.MethodGet, "/console/api/keys/:id/events"}:    rbac.AuditRead,
	// Quota.
	{http.MethodGet, "/console/api/projects/:id/quota"}: rbac.Read,
	// Usage.
	{http.MethodGet, "/console/api/usage"}:                      rbac.Read,
	{http.MethodGet, "/console/api/usage/summary"}:              rbac.Read,
	{http.MethodPost, "/console/api/usage/exports"}:             rbac.Read,
	{http.MethodGet, "/console/api/usage/exports/:id"}:          rbac.Read,
	{http.MethodGet, "/console/api/usage/exports/:id/download"}: rbac.Read,
	// Call records.
	{http.MethodGet, "/console/api/call-records"}:             rbac.Read,
	{http.MethodGet, "/console/api/call-records/:request_id"}: rbac.Read,
	// Model catalog.
	{http.MethodGet, "/console/api/models"}:         rbac.Read,
	{http.MethodGet, "/console/api/models/summary"}: rbac.Read,
	// Audit events.
	{http.MethodGet, "/console/api/audit-events"}: rbac.AuditRead,
	// Personal API Key (all active roles; own key only — SelfManage for
	// writes, Read for the metadata read).
	{http.MethodGet, "/console/api/personal/api-key"}:         rbac.Read,
	{http.MethodPost, "/console/api/personal/api-key"}:        rbac.SelfManage,
	{http.MethodPost, "/console/api/personal/api-key/rotate"}: rbac.SelfManage,
	// Personal quota / usage read (all active roles; own data only).
	{http.MethodGet, "/console/api/personal/quota"}: rbac.Read,
	{http.MethodGet, "/console/api/personal/usage"}: rbac.Read,
	// Quota Requests (all active roles; own requests only — SelfManage for
	// writes, Read for the list).
	{http.MethodPost, "/console/api/personal/quota-requests"}:            rbac.SelfManage,
	{http.MethodGet, "/console/api/personal/quota-requests"}:             rbac.Read,
	{http.MethodPost, "/console/api/personal/quota-requests/:id/cancel"}: rbac.SelfManage,
	// Owner/Admin Quota Request review.
	{http.MethodGet, "/console/api/quota-requests"}:              rbac.MemberManage,
	{http.MethodPost, "/console/api/quota-requests/:id/approve"}: rbac.MemberManage,
	{http.MethodPost, "/console/api/quota-requests/:id/reject"}:  rbac.MemberManage,
}

// routePattern is a compiled path pattern of literal and parameter segments.
type routePattern struct {
	method   string
	segments []string // ":name" marks a parameter segment
	perm     rbac.Permission
}

var compiledRoutes = compileRoutes()

func compileRoutes() []routePattern {
	out := make([]routePattern, 0, len(routePermissions))
	for k, p := range routePermissions {
		out = append(out, routePattern{
			method:   k.method,
			segments: strings.Split(strings.TrimPrefix(path.Clean(k.pattern), "/"), "/"),
			perm:     p,
		})
	}
	return out
}

// PermissionFor returns the permission governing method+requestPath, if the
// route is mapped. Literal segments take precedence over ":param" segments.
func PermissionFor(method, requestPath string) (rbac.Permission, bool) {
	segs := strings.Split(strings.TrimPrefix(path.Clean(requestPath), "/"), "/")
	bestScore := -1
	var best rbac.Permission
	found := false
	for _, rp := range compiledRoutes {
		if rp.method != method || len(rp.segments) != len(segs) {
			continue
		}
		score, ok := matchPattern(rp.segments, segs)
		if !ok {
			continue
		}
		if score > bestScore {
			bestScore, best, found = score, rp.perm, true
		}
	}
	return best, found
}

// matchPattern returns the number of literal segments matched and whether
// every segment matches; parameter segments match any non-empty segment.
func matchPattern(pattern, segs []string) (int, bool) {
	score := 0
	for i, p := range pattern {
		if strings.HasPrefix(p, ":") {
			if segs[i] == "" {
				return 0, false
			}
			continue
		}
		if p != segs[i] {
			return 0, false
		}
		score++
	}
	return score, true
}

// RBACMiddleware enforces the console control-plane RBAC matrix
// (docs/api/console-api.md §3). On every protected request it re-reads the
// caller's membership role from the database — never trusting a session
// snapshot — so role changes and member removals take effect immediately, and
// returns 403 forbidden when the role lacks the route's permission.
type RBACMiddleware struct {
	db *sql.DB
}

// NewRBACMiddleware creates the RBAC middleware backed by db.
func NewRBACMiddleware(db *sql.DB) *RBACMiddleware {
	return &RBACMiddleware{db: db}
}

// Handle wraps next with the RBAC check.
func (m *RBACMiddleware) Handle(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sess := auth.SessionFromContext(r.Context())
		if sess == nil || sess.UserID == "" || sess.CurrentOrgID == "" {
			apperror.Write(w, r, apperror.Unauthenticated())
			return
		}
		perm, ok := PermissionFor(r.Method, r.URL.Path)
		if !ok {
			logx.WithContext(r.Context()).Errorf("rbac: no permission mapping for %s %s", r.Method, r.URL.Path)
			apperror.Write(w, r, apperror.New("internal_error", ""))
			return
		}
		role, err := m.liveRole(r.Context(), sess.UserID, sess.CurrentOrgID)
		if errors.Is(err, ErrNoActiveMembership) {
			apperror.Write(w, r, apperror.Forbidden())
			return
		}
		if err != nil {
			logx.WithContext(r.Context()).Errorf("rbac: load role: %v", err)
			apperror.Write(w, r, apperror.New("internal_error", ""))
			return
		}
		if !rbac.Can(role, perm) {
			apperror.Write(w, r, apperror.Forbidden())
			return
		}
		// Keep the session snapshot consistent with the live role for logic
		// downstream (the session value is per-request).
		sess.Role = role
		next(w, r.WithContext(rbac.WithRole(r.Context(), role)))
	}
}

// liveRole reads the caller's current active membership role in orgID from
// the database.
func (m *RBACMiddleware) liveRole(ctx context.Context, userID, orgID string) (string, error) {
	var role string
	err := m.db.QueryRowContext(ctx, `
		SELECT role FROM memberships
		WHERE user_id = $1 AND org_id = $2 AND status = 'active' AND deleted_at IS NULL`,
		userID, orgID).Scan(&role)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNoActiveMembership
	}
	if err != nil {
		return "", fmt.Errorf("query membership role: %w", err)
	}
	return role, nil
}
