// Package httpmw contains the shared HTTP middleware for the control-plane and
// ops APIs: CSRF double-check, JSON-only content-type enforcement, security
// response headers and the request-ID middleware.
//
// CSRF (ADR-0014, docs/architecture/console-identity.md §5): every write
// (POST/PATCH/PUT/DELETE) must carry the session-bound X-CSRF-Token header and
// an Origin or Referer matching the configured site origin; otherwise 403
// csrf_failed. Only application/json requests are accepted on the control
// plane (form/text content types are rejected).
package httpmw

import (
	"context"
	"crypto/subtle"
	"mime"
	"net/http"
	"net/url"
	"strings"

	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/clientinfo"
	"github.com/poorCode/sass-platform/backend/internal/reqid"
	"github.com/zeromicro/go-zero/core/logx"
)

// HeaderCSRFToken is the custom header carrying the session-bound CSRF token.
const HeaderCSRFToken = "X-CSRF-Token"

// CSRFConfig configures the CSRF middleware.
type CSRFConfig struct {
	// SiteOrigin is the configured browser origin (scheme://host[:port]) that
	// Origin/Referer must match exactly.
	SiteOrigin string
	// ExpectedToken returns the CSRF token bound to the current session; ""
	// when the request has no session (then every write is rejected).
	// Defaults to ContextCSRFToken.
	ExpectedToken func(r *http.Request) string
	// Exempt reports whether a request is exempt from CSRF checks (login,
	// accept-invite, reset-password, client-errors, ...).
	Exempt func(r *http.Request) bool
}

// csrfTokenKey is the context key for the session-bound CSRF token.
type csrfTokenKey struct{}

// WithCSRFToken stores the session-bound CSRF token in ctx (set by the auth
// middleware when it loads the session).
func WithCSRFToken(ctx context.Context, token string) context.Context {
	return context.WithValue(ctx, csrfTokenKey{}, token)
}

// ContextCSRFToken returns the CSRF token stored in ctx by the auth middleware.
func ContextCSRFToken(r *http.Request) string {
	tok, _ := r.Context().Value(csrfTokenKey{}).(string)
	return tok
}

// Handler returns the CSRF middleware as a go-zero rest.Middleware-compatible
// handler wrapper.
func (c CSRFConfig) Handler(next http.HandlerFunc) http.HandlerFunc {
	expected := c.ExpectedToken
	if expected == nil {
		expected = ContextCSRFToken
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if !isWriteMethod(r.Method) || (c.Exempt != nil && c.Exempt(r)) {
			next(w, r)
			return
		}
		if !c.check(r, expected) {
			apperror.Write(w, r, apperror.CSRFFailed())
			return
		}
		next(w, r)
	}
}

func isWriteMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPatch, http.MethodPut, http.MethodDelete:
		return true
	}
	return false
}

func (c CSRFConfig) check(r *http.Request, expected func(*http.Request) string) bool {
	want := expected(r)
	got := r.Header.Get(HeaderCSRFToken)
	if want == "" || got == "" || !constantTimeEqual(want, got) {
		return false
	}
	return c.originMatches(r)
}

// originMatches checks the Origin header, or the Referer when Origin is absent,
// against SiteOrigin (exact scheme + host + port).
func (c CSRFConfig) originMatches(r *http.Request) bool {
	if c.SiteOrigin == "" {
		return false
	}
	site, err := url.Parse(c.SiteOrigin)
	if err != nil || site.Scheme == "" || site.Host == "" {
		return false
	}
	raw := r.Header.Get("Origin")
	if raw != "" {
		if raw == "null" {
			return false
		}
		o, err := url.Parse(raw)
		return err == nil && sameOrigin(site, o)
	}
	ref := r.Header.Get("Referer")
	if ref == "" {
		return false
	}
	u, err := url.Parse(ref)
	if err != nil {
		return false
	}
	return sameOrigin(site, u)
}

func sameOrigin(a, b *url.URL) bool {
	if !strings.EqualFold(a.Scheme, b.Scheme) {
		return false
	}
	return strings.EqualFold(a.Host, b.Host)
}

// constantTimeEqual compares two strings without leaking content via timing.
// Different lengths compare unequal immediately (the CSRF token is a fixed
// 256-bit random value, so length does not carry secret content).
func constantTimeEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// RequireJSON rejects write requests (POST/PATCH/PUT/DELETE) that carry a
// Content-Type other than application/json, and write requests that declare a
// non-empty body without a Content-Type at all (the control-plane API only
// accepts JSON, docs/architecture/console-identity.md §5). A write without a
// body (Content-Length 0/absent, e.g. a bodyless DELETE) passes; GET/HEAD
// always pass.
func RequireJSON(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next(w, r)
			return
		}
		ct := r.Header.Get("Content-Type")
		if ct == "" {
			if r.ContentLength > 0 || len(r.TransferEncoding) > 0 {
				apperror.Write(w, r, apperror.InvalidRequest("Content-Type must be application/json."))
				return
			}
			next(w, r)
			return
		}
		mediaType, _, err := mime.ParseMediaType(ct)
		if err != nil || !strings.EqualFold(mediaType, "application/json") {
			apperror.Write(w, r, apperror.InvalidRequest("Content-Type must be application/json."))
			return
		}
		next(w, r)
	}
}

// SecurityHeaders adds the control-plane/ops response headers
// (docs/architecture/console-identity.md §5).
func SecurityHeaders(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Content-Security-Policy", "frame-ancestors 'none'")
		next(w, r)
	}
}

// RequestID generates a request ID before auth runs, stores it in the request
// context and echoes it on every response (including 401/429/5xx and streams).
// It also captures the client IP and truncated user agent into the context
// for audit events.
func RequestID(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := reqid.NewRequest()
		ctx := reqid.WithContext(r.Context(), id)
		ip, ua := clientinfo.FromRequest(r)
		ctx = WithClientInfo(ctx, ip, ua)
		w.Header().Set(reqid.HeaderRequestID, id)
		ctx = logx.ContextWithFields(ctx, logx.Field("request_id", id))
		next(w, r.WithContext(ctx))
	}
}

// clientInfoKey is the context key for the parsed client IP / user agent.
type clientInfoKey struct{}

// ClientInfo is the client IP and user agent captured for the request.
type ClientInfo struct {
	IP        string
	UserAgent string
}

// WithClientInfo stores client IP and UA in ctx.
func WithClientInfo(ctx context.Context, ip, ua string) context.Context {
	return context.WithValue(ctx, clientInfoKey{}, ClientInfo{IP: ip, UserAgent: ua})
}

// ClientInfoFromContext returns the client info stored in ctx (zero value
// when absent).
func ClientInfoFromContext(ctx context.Context) ClientInfo {
	v, _ := ctx.Value(clientInfoKey{}).(ClientInfo)
	return v
}
