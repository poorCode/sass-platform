package auth

import (
	"context"
	"time"
)

// Session is the validated ops session context for a request.
type Session struct {
	SessionID         string
	TokenHash         string
	OpsUserID         string
	Email             string
	Status            string
	CSRFToken         string
	IdleExpiresAt     time.Time
	AbsoluteExpiresAt time.Time
	CreatedAt         time.Time
}

type sessionCtxKey struct{}

// WithSession stores the validated ops session in ctx (set by the auth middleware).
func WithSession(ctx context.Context, s *Session) context.Context {
	return context.WithValue(ctx, sessionCtxKey{}, s)
}

// SessionFromContext returns the ops session stored in ctx, or nil.
func SessionFromContext(ctx context.Context) *Session {
	if ctx == nil {
		return nil
	}
	s, _ := ctx.Value(sessionCtxKey{}).(*Session)
	return s
}
