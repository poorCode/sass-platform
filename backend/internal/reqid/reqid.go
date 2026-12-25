// Package reqid manages the platform request ID (`req_` + ULID) carried in
// context, response headers and logs. request_id is always present and never
// sampled (ADR-0017), and is distinct from the OTel trace_id.
package reqid

import (
	"context"
	"github.com/poorCode/sass-platform/backend/internal/ids"
)

const (
	// HeaderRequestID is the response/request header carrying the platform
	// request ID on every response.
	HeaderRequestID = "x-request-id"
	// HeaderClientRequestID is the optional client-supplied correlation header,
	// echoed back when valid (ASCII, <= 512 chars).
	HeaderClientRequestID = "X-Client-Request-Id"
)

// New is the injectable generator used by NewRequest; tests replace it with a
// deterministic sequence.
var New ids.Generator = ids.Real

// NewRequest returns a fresh `req_` + ULID.
func NewRequest() string {
	if New == nil {
		New = ids.Real
	}
	return New("req_")
}

// WithContext stores id in ctx.
func WithContext(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, ctxKey{}, id)
}

// FromContext returns the request ID stored in ctx, or "" when absent.
func FromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(ctxKey{}).(string)
	return v
}

type ctxKey struct{}
