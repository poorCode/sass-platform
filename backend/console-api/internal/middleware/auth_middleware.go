// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package middleware

import (
	"net/http"

	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/httpmw"
	"github.com/poorCode/sass-platform/backend/internal/obslog"
	"github.com/poorCode/sass-platform/backend/internal/otelx"
)

// AuthMiddleware validates the console session cookie (__Host-session), loads
// the session (Redis hot path, PG fallback) and stores it in the request
// context for handlers. It returns 401 unauthenticated when the session is
// missing/invalid, and 403 organization_suspended when the current org is
// suspended (except logout and GET /session; docs/api/console-api.md §7).
type AuthMiddleware struct {
	auth *auth.Service
}

func NewAuthMiddleware(authSvc *auth.Service) *AuthMiddleware {
	return &AuthMiddleware{auth: authSvc}
}

func (m *AuthMiddleware) Handle(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(auth.SessionCookieName)
		if err != nil || c.Value == "" {
			apperror.Write(w, r, apperror.Unauthenticated())
			return
		}
		sess, err := m.auth.Authenticate(r.Context(), c.Value)
		if err != nil {
			apperror.Write(w, r, err)
			return
		}
		if sess.OrgStatus == "suspended" && !suspendedOrgAllowed(r) {
			apperror.Write(w, r, apperror.OrganizationSuspended())
			return
		}
		ctx := auth.WithSession(r.Context(), sess)
		ctx = auth.WithRawSessionCookie(ctx, c.Value)
		ctx = httpmw.WithCSRFToken(ctx, sess.CSRFToken)
		// T-OBS-02: the summary log carries the tenant org id.
		obslog.SetOrg(ctx, sess.CurrentOrgID)
		otelx.SetTenantAttrs(ctx, sess.CurrentOrgID, "", "")
		next(w, r.WithContext(ctx))
	}
}

// suspendedOrgAllowed reports the endpoints still reachable while the current
// org is suspended: logout and GET /session (docs/api/console-api.md §7).
func suspendedOrgAllowed(r *http.Request) bool {
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/console/api/auth/logout":
		return true
	case r.Method == http.MethodGet && r.URL.Path == "/console/api/session":
		return true
	}
	return false
}
