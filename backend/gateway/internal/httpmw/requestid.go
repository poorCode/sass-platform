// Package httpmw contains the gateway-only HTTP middleware: request ID
// generation and X-Client-Request-Id validation
// (docs/api/v1-contract.md §4, docs/architecture/data-plane-gateway.md §5).
//
// The shared internal/httpmw.RequestID is control-plane specific (it also
// captures client IP/user agent for audit events); the gateway generates the
// request ID before authentication and writes x-request-id on every response,
// including 404/405 handlers registered through rest.WithNotFoundHandler /
// rest.WithNotAllowedHandler (which run outside the go-zero middleware chain).
package httpmw

import (
	"net/http"
	"strings"

	"github.com/poorCode/sass-platform/backend/internal/reqid"
	"github.com/zeromicro/go-zero/core/logx"
)

// MaxClientRequestIDLen is the maximum accepted X-Client-Request-Id length.
const MaxClientRequestIDLen = 512

// RequestID generates a `req_` + ULID before auth runs, stores it in the
// request context, and sets the x-request-id response header on every
// response (including 401/429/5xx and streamed responses).
func RequestID(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := reqid.FromContext(r.Context())
		if id == "" {
			id = canaryRequestID(r)
		}
		if id == "" {
			id = reqid.NewRequest()
		}
		ctx := reqid.WithContext(r.Context(), id)
		ctx = logx.ContextWithFields(ctx, logx.Field("request_id", id))
		w.Header().Set(reqid.HeaderRequestID, id)
		next(w, r.WithContext(ctx))
	}
}

// canaryHopHeader and headerCanaryRequestID keep the stable gateway's
// request_id across the per-Project canary hop (deployment.md §6.2): the
// canary adopts the propagated id so the client's x-request-id matches the
// canary CallRecord. Adoption only happens on a hopped request whose header
// is a well-formed platform request id.
const (
	canaryHopHeader        = "X-Canary-Hop"
	headerCanaryRequestID  = "X-Request-Id"
	requestIDPrefix        = "req_"
	requestIDPayloadLength = 26
)

func canaryRequestID(r *http.Request) string {
	if r.Header.Get(canaryHopHeader) == "" {
		return ""
	}
	v := r.Header.Get(headerCanaryRequestID)
	if len(v) != len(requestIDPrefix)+requestIDPayloadLength || !strings.HasPrefix(v, requestIDPrefix) {
		return ""
	}
	for i := len(requestIDPrefix); i < len(v); i++ {
		c := v[i]
		if !(c >= '0' && c <= '9' || c >= 'A' && c <= 'Z') {
			return ""
		}
	}
	return v
}

// WithRequestID wraps an http.Handler with the RequestID middleware. It is
// used for the 404/405 handlers that go-zero dispatches outside the global
// middleware chain.
func WithRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		RequestID(next.ServeHTTP)(w, r)
	})
}

// ValidClientRequestID reports whether v is valid per v1-contract §4: ASCII
// only (printable, 0x20..0x7e) and at most 512 characters. An empty value is
// valid (the header is optional).
func ValidClientRequestID(v string) bool {
	if len(v) > MaxClientRequestIDLen {
		return false
	}
	for i := 0; i < len(v); i++ {
		if v[i] < 0x20 || v[i] > 0x7e {
			return false
		}
	}
	return true
}

// ClientRequestID validates the optional X-Client-Request-Id header and, when
// valid, echoes it in the response header. It returns the validated value
// ("" when absent) and, for an invalid value, the platform 400 error.
func ClientRequestID(w http.ResponseWriter, r *http.Request) (string, bool) {
	v := r.Header.Get(reqid.HeaderClientRequestID)
	if v == "" {
		return "", true
	}
	if !ValidClientRequestID(v) {
		return "", false
	}
	w.Header().Set(reqid.HeaderClientRequestID, v)
	return v, true
}

// TrimClientRequestID trims surrounding whitespace from a raw header value;
// callers use Header.Get which already normalises the header key.
func TrimClientRequestID(v string) string { return strings.TrimSpace(v) }
