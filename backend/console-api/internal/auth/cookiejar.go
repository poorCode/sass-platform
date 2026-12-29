package auth

import (
	"context"
	"net/http"

	"github.com/poorCode/sass-platform/backend/internal/sessionstore"
)

// The request-scoped cookie jar and raw-session-cookie helpers are the shared
// sessionstore implementations, re-exported for the console auth package.

// CookieJar collects Set-Cookie headers a logic layer wants written after the
// handler returns.
type CookieJar = sessionstore.CookieJar

// WithCookieJar returns a context carrying a fresh CookieJar.
func WithCookieJar(ctx context.Context) (context.Context, *CookieJar) {
	return sessionstore.WithCookieJar(ctx)
}

// CookieJarFromContext returns the request's CookieJar, or a fresh throwaway
// one when absent (tests calling logic directly).
func CookieJarFromContext(ctx context.Context) *CookieJar {
	return sessionstore.CookieJarFromContext(ctx)
}

// CookieJarMiddleware puts a fresh CookieJar in the request context so logic
// layers can queue Set-Cookie headers (global middleware in server.New).
func CookieJarMiddleware(next http.HandlerFunc) http.HandlerFunc {
	return sessionstore.CookieJarMiddleware(next)
}

// WriteCookies flushes the request's queued Set-Cookie headers to w.
func WriteCookies(w http.ResponseWriter, r *http.Request) {
	sessionstore.WriteCookies(w, r)
}

// WithRawSessionCookie stores the request's raw session cookie value in ctx.
func WithRawSessionCookie(ctx context.Context, token string) context.Context {
	return sessionstore.WithRawSessionCookie(ctx, token)
}

// RawSessionCookieFromContext returns the raw session cookie stored in ctx, or "".
func RawSessionCookieFromContext(ctx context.Context) string {
	return sessionstore.RawSessionCookieFromContext(ctx)
}
