// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package middleware

import (
	"net/http"

	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/httpmw"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/auth"
)

// AuthMiddleware validates the ops session cookie (__Host-ops_session), loads
// the session (Redis hot path, PG fallback) and stores it in the request
// context for handlers. It returns 401 unauthenticated when the session is
// missing/invalid (docs/architecture/ops-console.md §3.3, §4.1). It does NOT
// recognise the tenant console cookie.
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
		ctx := auth.WithSession(r.Context(), sess)
		ctx = auth.WithRawSessionCookie(ctx, c.Value)
		ctx = httpmw.WithCSRFToken(ctx, sess.CSRFToken)
		next(w, r.WithContext(ctx))
	}
}
