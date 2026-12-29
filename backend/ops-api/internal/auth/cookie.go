// Package auth holds the ops authentication/session helpers shared by the
// generated ops handlers: the ops session cookie, CSRF token derivation, the
// 256-bit opaque session token, the failure counter and the session record.
// The session protocol itself lives in internal/sessionstore; this package
// binds it to the ops identity.
//
// Completely separate from the tenant console identity (ADR-0020,
// docs/architecture/ops-console.md §3): own tables (ops_users / ops_sessions),
// own cookie (__Host-ops_session), own Redis prefix (ops_session:<sha256>).
package auth

import (
	"net/http"

	"github.com/poorCode/sass-platform/backend/internal/sessionstore"
)

// SessionCookieName is the ops session cookie name (distinct from the tenant
// console `__Host-session` cookie so both can co-exist). The __Host- prefix
// requires Secure, Path=/ and no Domain attribute (host-only).
const SessionCookieName = "__Host-ops_session"

// SessionCachePrefix is the Redis key prefix for ops session snapshots.
const SessionCachePrefix = "ops_session:"

// opsCookieSpec is the ops session cookie configuration.
var opsCookieSpec = sessionstore.CookieSpec{Name: SessionCookieName}

// ClearSessionCookie returns the cookie that removes the ops session cookie.
func ClearSessionCookie(secure bool) *http.Cookie {
	return sessionstore.ClearCookie(opsCookieSpec, secure)
}

// DeriveCSRF derives the session-bound ops CSRF token from the ops session
// secret and the session token hash: HMAC-SHA256(secret, tokenHash) as
// lowercase hex. It is stable for the session lifetime and never stored.
func DeriveCSRF(secret, tokenHash string) string {
	return sessionstore.DeriveCSRF(secret, tokenHash)
}

// SessionCookieFor builds the ops session cookie for a freshly issued session.
func SessionCookieFor(st *SessionToken, secure bool) *http.Cookie {
	return sessionstore.CookieFor(opsCookieSpec, st, secure)
}
