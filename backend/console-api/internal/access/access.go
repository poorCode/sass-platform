// Package access holds the console control-plane authorization and input
// helpers shared by the projects and API-key services (IMP-07), complementing
// internal/org: live-membership permission checks, tenant scope derivation
// and current-password confirmation for sensitive operations
// (docs/api/console-api.md §3, §7; docs/architecture/console-identity.md §7).
//
// Every check reads the caller's live active membership from the database;
// the session's Role snapshot is never trusted for authorization (T-ISO-04).
package access

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/password"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
	"github.com/poorCode/sass-platform/backend/internal/tenant"
)

// MaxNameLength is the maximum length (in runes) of project and API-key
// names validated by CleanName.
const MaxNameLength = 100

// Actor is the caller's live active Membership in the session's current
// Organization, resolved once per request by Resolve and carried in the
// request context (WithActor). The middleware resolves it before route
// permission checks; service methods consult the same Actor through
// RequirePermission instead of re-reading memberships.
type Actor struct {
	MemberID string
	UserID   string
	OrgID    string
	Role     string
}

type actorCtxKey struct{}

// WithActor stores the resolved live Actor in ctx (set by the RBAC middleware
// after a successful Resolve).
func WithActor(ctx context.Context, a *Actor) context.Context {
	return context.WithValue(ctx, actorCtxKey{}, a)
}

// ActorFromContext returns the live Actor stored in ctx, or nil when absent.
func ActorFromContext(ctx context.Context) *Actor {
	if ctx == nil {
		return nil
	}
	a, _ := ctx.Value(actorCtxKey{}).(*Actor)
	return a
}

// Resolve loads the caller's live active membership in the session's current
// org and returns it as the request's Actor. It returns 401 unauthenticated
// (no session) / 403 forbidden (no active membership).
func Resolve(ctx context.Context, db *sql.DB, sess *auth.Session) (*Actor, error) {
	if sess == nil || sess.UserID == "" || sess.CurrentOrgID == "" {
		return nil, apperror.Unauthenticated()
	}
	scope, serr := tenant.NewScope(sess.CurrentOrgID)
	if serr != nil {
		return nil, apperror.Unauthenticated()
	}
	a := &Actor{UserID: sess.UserID, OrgID: sess.CurrentOrgID}
	err := tenant.NewScoped(db, scope).QueryRow(ctx, `
		SELECT mem_id, role FROM memberships
		WHERE org_id = $1 AND user_id = $2 AND status = 'active' AND deleted_at IS NULL`,
		sess.UserID).Scan(&a.MemberID, &a.Role)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.Forbidden()
	}
	if err != nil {
		return nil, fmt.Errorf("access: load caller membership: %w", err)
	}
	return a, nil
}

// RequirePermission checks that the caller's live role holds perm. It uses
// the Actor already resolved for this request (WithActor) when it belongs to
// the same (user, org); otherwise — service calls outside the HTTP middleware
// chain, such as unit tests — it resolves the live membership from the
// database. It returns the caller's membership id and live role, or 401
// unauthenticated (no session) / 403 forbidden (no active membership or
// insufficient role).
func RequirePermission(ctx context.Context, db *sql.DB, sess *auth.Session, perm rbac.Permission) (memID, role string, err error) {
	if sess == nil || sess.UserID == "" || sess.CurrentOrgID == "" {
		return "", "", apperror.Unauthenticated()
	}
	a := ActorFromContext(ctx)
	if a == nil || a.UserID != sess.UserID || a.OrgID != sess.CurrentOrgID {
		a, err = Resolve(ctx, db, sess)
		if err != nil {
			return "", "", err
		}
	}
	if !rbac.Can(a.Role, perm) {
		return "", "", apperror.Forbidden()
	}
	return a.MemberID, a.Role, nil
}

// ScopeFor returns the tenant scope of the session's current org.
func ScopeFor(sess *auth.Session) (tenant.Scope, error) {
	if sess == nil {
		return tenant.Scope{}, apperror.Unauthenticated()
	}
	scope, err := sess.Scope()
	if err != nil {
		return tenant.Scope{}, apperror.Unauthenticated()
	}
	return scope, nil
}

// VerifyPassword confirms the caller's current password for sensitive
// operations (console-identity.md §7: DELETE /projects/:id). A missing
// password is 400 validation_failed (param password); a wrong one is 401
// invalid_credentials.
func VerifyPassword(ctx context.Context, db *sql.DB, userID, pw string) error {
	if pw == "" {
		return apperror.ValidationFailed("password", "password is required")
	}
	var hash string
	err := db.QueryRowContext(ctx, `SELECT password_hash FROM users WHERE user_id = $1 AND deleted_at IS NULL`, userID).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return apperror.Unauthenticated()
	}
	if err != nil {
		return fmt.Errorf("access: load caller password: %w", err)
	}
	ok, verr := password.Verify(pw, hash)
	if verr != nil || !ok {
		return apperror.InvalidCredentials()
	}
	return nil
}

// SessionOrgID returns the session's current org id from the request context,
// or "" when the request has no session. It is the orgID callback for
// idempotency.Wrap in console-api handlers.
func SessionOrgID(r *http.Request) string {
	if sess := auth.SessionFromContext(r.Context()); sess != nil {
		return sess.CurrentOrgID
	}
	return ""
}

// SessionScopeID returns a per-member idempotency scope derived from the
// session's current org and user, or "" when the request has no session.
// Personal endpoints (personal API key create/rotate, quota request create)
// use it as the idempotency.Wrap scope callback so an Idempotency-Key used by
// one member of an org can never replay another member's stored response
// (which for key create/rotate carries the one-time plaintext secret).
func SessionScopeID(r *http.Request) string {
	sess := auth.SessionFromContext(r.Context())
	if sess == nil || sess.CurrentOrgID == "" || sess.UserID == "" {
		return ""
	}
	return sess.CurrentOrgID + ":" + sess.UserID
}

// CleanName trims a project/key name and validates it is non-empty and at
// most MaxNameLength runes. Failures are 400 validation_failed (param name).
func CleanName(name string) (string, error) {
	n := strings.TrimSpace(name)
	if n == "" {
		return "", apperror.ValidationFailed("name", "name is required")
	}
	if utf8.RuneCountInString(n) > MaxNameLength {
		return "", apperror.ValidationFailed("name", "name must be at most 100 characters")
	}
	return n, nil
}
