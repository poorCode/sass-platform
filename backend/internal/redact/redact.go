// Package redact scrubs sensitive values from log fields and free-form text
// (T-OBS-01, docs/operations/observability.md §2, docs/operations/audit-and-privacy.md §4).
//
// It is the last-line-of-defence filter: every API key (`sk-...`), Bearer
// token, Cookie/Set-Cookie value, password, CSRF token and invite/reset token
// is replaced with [REDACTED]. Callers should still avoid passing secrets in
// the first place.
package redact

import (
	"encoding/json"
	"regexp"
	"strings"
)

// Placeholder is the replacement text for every scrubbed value.
const Placeholder = "[REDACTED]"

// Sensitive wraps a string so go-zero logx masks it via MaskSensitive().
type Sensitive string

// MaskSensitive implements logx.Sensitive.
func (s Sensitive) MaskSensitive() any {
	if s == "" {
		return ""
	}
	return Placeholder
}

// String implements fmt.Stringer, so formatting a Sensitive never prints the
// underlying value.
func (s Sensitive) String() string {
	return s.MaskSensitive().(string)
}

// GoString implements fmt.GoStringer for %#v formatting.
func (s Sensitive) GoString() string {
	return s.MaskSensitive().(string)
}

var (
	// sk- followed by a run of base62-ish characters. The masked display form
	// (`sk-…abcd` with an ellipsis) does not match.
	apiKeyRe = regexp.MustCompile(`sk-[A-Za-z0-9_-]{16,}`)

	// Bearer <token> (Authorization-style).
	bearerRe = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]+`)

	// Cookie: / Set-Cookie: header values (to end of line).
	cookieRe = regexp.MustCompile(`(?i)\b(Set-Cookie|Cookie)\s*:\s*[^\r\n]*`)

	// Named security headers (X-Client-Request-Id is a correlation id, not a
	// credential, so it is left intact).
	headerTokenRe = regexp.MustCompile(`(?i)\b(X-CSRF-Token|Proxy-Authorization|Authorization)\s*:\s*[^\r\n]*`)

	// JSON-style "key": "value" for sensitive keys.
	jsonFieldRe = regexp.MustCompile(`(?i)"(password|password_hash|passwd|secret|token|token_hash|csrf_token|access_token|refresh_token|invite_token|reset_token|session_token|api_key|authorization|cookie)"\s*:\s*"[^"]*"`)

	// key=value form fields for passwords/tokens.
	kvFieldRe = regexp.MustCompile(`(?i)\b(password|passwd|pwd|token|secret|csrf_token|api_key)\s*=\s*[^\s&;"',]*`)

	// Invite/reset token paths: /invite/<token>, /reset/<token>.
	tokenPathRe = regexp.MustCompile(`(/(?:invite|reset)/)[A-Za-z0-9_-]{16,}`)
)

// Scrub replaces every sensitive pattern in s with [REDACTED]. It is
// idempotent: scrubbing an already-scrubbed string returns it unchanged.
func Scrub(s string) string {
	if s == "" {
		return s
	}
	s = apiKeyRe.ReplaceAllString(s, Placeholder)
	s = bearerRe.ReplaceAllString(s, "Bearer "+Placeholder)
	s = cookieRe.ReplaceAllString(s, "$1: "+Placeholder)
	s = headerTokenRe.ReplaceAllString(s, "$1: "+Placeholder)
	s = jsonFieldRe.ReplaceAllString(s, `"$1":"`+Placeholder+`"`)
	s = kvFieldRe.ReplaceAllString(s, "$1="+Placeholder)
	s = tokenPathRe.ReplaceAllString(s, "${1}"+Placeholder)
	return s
}

// sensitiveKey reports whether a structured-log field name carries a secret
// and should be redacted wholesale. Token *count* fields (`input_tokens`,
// `total_tokens`, `max_output_tokens`, ...) and `tokenizer` are metrics, not
// credentials, so they are kept; a field is sensitive when its name contains
// password/secret/cookie/authorization/api_key/credential/csrf or is a
// token credential (`token`, `tokens`, `*_token`, `*_token_hash`).
func sensitiveKey(key string) bool {
	k := strings.ToLower(key)
	if isMetricKey(k) {
		return false
	}
	for _, needle := range []string{"password", "passwd", "secret", "cookie", "authorization", "api_key", "apikey", "csrf", "credential"} {
		if strings.Contains(k, needle) {
			return true
		}
	}
	// Exact token names and *_token suffixes (not *_tokens plural counts).
	if k == "token" || k == "tokens" {
		return true
	}
	if strings.HasSuffix(k, "_token") || strings.HasSuffix(k, "_token_hash") {
		return true
	}
	return false
}

// isMetricKey reports whether key is a token-count/metric field that is safe
// to log (e.g. input_tokens, total_tokens, max_output_tokens, tokenizer).
func isMetricKey(k string) bool {
	if k == "tokenizer" || k == "token_type" {
		return true
	}
	return strings.HasSuffix(k, "_tokens") || strings.HasSuffix(k, "_token_count") || strings.HasPrefix(k, "tokens_")
}

// ScrubMap returns a copy of fields with string values scrubbed and values of
// sensitive keys replaced by [REDACTED]. Nested maps are JSON-encoded (and
// scrubbed) so a log field is always a string. The input map is not mutated.
func ScrubMap(fields map[string]any) map[string]any {
	out := make(map[string]any, len(fields))
	for k, v := range fields {
		if sensitiveKey(k) {
			out[k] = Placeholder
			continue
		}
		switch val := v.(type) {
		case string:
			out[k] = Scrub(val)
		case Sensitive:
			out[k] = Placeholder
		case map[string]any:
			b, err := json.Marshal(ScrubMap(val))
			if err != nil {
				out[k] = Placeholder
				continue
			}
			out[k] = Scrub(string(b))
		default:
			out[k] = v
		}
	}
	return out
}

// ScrubHeader scrubs a single HTTP header value, redacting the value outright
// when the header name is a credential-bearing one.
func ScrubHeader(name, value string) string {
	switch strings.ToLower(name) {
	case "cookie", "set-cookie", "authorization", "proxy-authorization", "x-csrf-token":
		if value == "" {
			return ""
		}
		return Placeholder
	}
	return Scrub(value)
}
