// Package auth holds the console authentication/session helpers shared by the
// generated auth handlers: the session cookie, CSRF token derivation, the
// 256-bit opaque session token, the failure counter and the session record.
// The session protocol itself lives in internal/sessionstore; this package
// binds it to the console identity (ADR-0013, ADR-0014).
//
// Design: docs/architecture/console-identity.md §3-§5, ADR-0013, ADR-0014.
package auth

import (
	"net/http"

	"github.com/poorCode/sass-platform/backend/internal/sessionstore"
)

// SessionCookieName is the console session cookie name. The __Host- prefix
// requires Secure, Path=/ and no Domain attribute (host-only).
const SessionCookieName = "__Host-session"

// sessionCookieSpec is the console session cookie configuration.
var sessionCookieSpec = sessionstore.CookieSpec{Name: SessionCookieName}

// ClearSessionCookie returns the cookie that removes the session cookie.
func ClearSessionCookie(secure bool) *http.Cookie {
	return sessionstore.ClearCookie(sessionCookieSpec, secure)
}

// DeriveCSRF derives the session-bound CSRF token from the server secret and
// the session token hash: HMAC-SHA256(secret, tokenHash) as lowercase hex.
// It is stable for the session lifetime and never stored in the database.
func DeriveCSRF(secret, tokenHash string) string {
	return sessionstore.DeriveCSRF(secret, tokenHash)
}

// SessionCookieFor builds the session cookie for a freshly issued session
// (no expiry timestamps in the attribute list; Max-Age comes from the token).
func SessionCookieFor(st *SessionToken, secure bool) *http.Cookie {
	return sessionstore.CookieFor(sessionCookieSpec, st, secure)
}
