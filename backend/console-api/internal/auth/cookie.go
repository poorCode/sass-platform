// Package auth holds the console authentication/session helpers shared by the
// generated auth handlers: the session cookie, CSRF token derivation, the
// 256-bit opaque session token, the failure counter and the session record.
//
// Design: docs/architecture/console-identity.md §3-§5, ADR-0013, ADR-0014.
package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"time"
)

// SessionCookieName is the console session cookie name. The __Host- prefix
// requires Secure, Path=/ and no Domain attribute (host-only).
const SessionCookieName = "__Host-session"

// SessionCookie builds the session cookie for token. maxAge is the remaining
// absolute lifetime in seconds (absoluteExpiresAt - now).
func SessionCookie(token string, now, absoluteExpiresAt time.Time, secure bool) *http.Cookie {
	maxAge := int(absoluteExpiresAt.Sub(now).Seconds())
	if maxAge < 1 {
		maxAge = 1
	}
	return &http.Cookie{
		Name:     SessionCookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	}
}

// ClearSessionCookie returns the cookie that removes the session cookie.
func ClearSessionCookie() *http.Cookie {
	return &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	}
}

// DeriveCSRF derives the session-bound CSRF token from the server secret and
// the session token hash: HMAC-SHA256(secret, tokenHash) as lowercase hex.
// It is stable for the session lifetime and never stored in the database.
func DeriveCSRF(secret, tokenHash string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(tokenHash))
	return hex.EncodeToString(mac.Sum(nil))
}

// WriteSessionCookie sets the session cookie for a freshly issued session.
func WriteSessionCookie(w http.ResponseWriter, st *SessionToken, secure bool) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    st.Token,
		Path:     "/",
		MaxAge:   st.MaxAge,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
}

// WriteClearSessionCookie removes the session cookie from the browser.
func WriteClearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, ClearSessionCookie())
}

// SessionCookieFor builds the session cookie for a freshly issued session
// (no expiry timestamps in the attribute list; Max-Age comes from the token).
func SessionCookieFor(st *SessionToken, secure bool) *http.Cookie {
	return &http.Cookie{
		Name:     SessionCookieName,
		Value:    st.Token,
		Path:     "/",
		MaxAge:   st.MaxAge,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	}
}
