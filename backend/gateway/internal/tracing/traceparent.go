// Package tracing builds the W3C traceparent header forwarded to the Router
// (docs/architecture/data-plane-gateway.md §5). Since IMP-17 the gateway
// prefers the OTel propagator (internal/otelx.TraceparentFromContext) and
// falls back to this package only when no OTel tracer provider is configured
// (e.g. unit tests or tracing disabled).
package tracing

import (
	"crypto/rand"
	"encoding/hex"
	"strings"
)

// Traceparent returns a valid W3C traceparent for the outgoing Router
// request. When incoming is a valid version-00 traceparent its trace-id and
// flags are kept and a fresh span-id is generated; otherwise a fresh trace-id,
// span-id and sampled flag (01) are generated.
func Traceparent(incoming string) string {
	flags := "01"
	traceID := ""
	if tid, fl, ok := parseIncoming(incoming); ok {
		traceID, flags = tid, fl
	}
	if traceID == "" {
		traceID = randomHex(16)
	}
	spanID := randomHex(8)
	return "00-" + traceID + "-" + spanID + "-" + flags
}

// parseIncoming validates a version-00 traceparent
// ("00-<32hex trace-id>-<16hex span-id>-<2hex flags>") and returns its
// trace-id and flags when valid and non-zero.
func parseIncoming(v string) (traceID, flags string, ok bool) {
	parts := strings.Split(strings.TrimSpace(v), "-")
	if len(parts) != 4 || parts[0] != "00" {
		return "", "", false
	}
	if !isHex(parts[1], 32) || !isHex(parts[2], 16) || !isHex(parts[3], 2) {
		return "", "", false
	}
	if strings.Trim(parts[1], "0") == "" || strings.Trim(parts[2], "0") == "" {
		return "", "", false
	}
	return parts[1], parts[3], true
}

func isHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand failure is unrecoverable for tracing; fall back to a
		// fixed non-zero id so the header stays valid.
		for i := range b {
			b[i] = 0xab
		}
	}
	if strings.Trim(hex.EncodeToString(b), "0") == "" {
		b[0] = 1
	}
	return hex.EncodeToString(b)
}
