package auth

import (
	"context"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/tenant"
)

// Session is the validated console session context for a request.
type Session struct {
	SessionID         string
	TokenHash         string
	UserID            string
	Email             string
	UserStatus        string
	CurrentOrgID      string
	Role              string
	OrgName           string
	OrgStatus         string
	OrgCreatedAt      time.Time
	CSRFToken         string
	IdleExpiresAt     time.Time
	AbsoluteExpiresAt time.Time
	CreatedAt         time.Time
}

// Org returns the tenant scope of the session's current organization.
func (s *Session) Scope() (tenant.Scope, error) {
	return tenant.NewScope(s.CurrentOrgID)
}

type sessionCtxKey struct{}

// WithSession stores the validated session in ctx (set by the auth
// middleware).
func WithSession(ctx context.Context, s *Session) context.Context {
	return context.WithValue(ctx, sessionCtxKey{}, s)
}

// SessionFromContext returns the session stored in ctx, or nil.
func SessionFromContext(ctx context.Context) *Session {
	if ctx == nil {
		return nil
	}
	s, _ := ctx.Value(sessionCtxKey{}).(*Session)
	return s
}
