package sessionstore

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
)

// CookieSpec is the cookie configuration of one identity. Each identity has
// its own cookie name (ADR-0020: the console `__Host-session` and the ops
// `__Host-ops_session` co-exist), while the attribute rules are shared: the
// `__Host-` prefix requires Secure, Path=/ and no Domain attribute (host-only),
// HttpOnly and SameSite=Lax.
type CookieSpec struct {
	// Name is the session cookie name ("__Host-session" or "__Host-ops_session").
	Name string
}

// CookieFor builds the session cookie for a freshly issued session (no expiry
// timestamps in the attribute list; Max-Age comes from the token).
func CookieFor(spec CookieSpec, tok *Token, secure bool) *http.Cookie {
	return &http.Cookie{
		Name:     spec.Name,
		Value:    tok.Token,
		Path:     "/",
		MaxAge:   tok.MaxAge,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	}
}

// ClearCookie returns the cookie that removes the session cookie.
func ClearCookie(spec CookieSpec, secure bool) *http.Cookie {
	return &http.Cookie{
		Name:     spec.Name,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   secure,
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
