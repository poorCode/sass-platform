package metering

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/poorCode/sass-platform/backend/internal/redact"
)

// MaxUpstreamErrorBytes caps the serialized call_records.upstream_error JSON
// (docs/operations/audit-and-privacy.md §4.1: whitelisted keys type/code/
// message truncated to ≤ 1KB, scrubbed of secrets before write).
const MaxUpstreamErrorBytes = 1024

// upstreamErrorSummary is the whitelisted upstream_error shape.
type upstreamErrorSummary struct {
	Type    string `json:"type,omitempty"`
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

// SanitizeUpstreamError keeps only the whitelisted keys type, code and
// message from an upstream error object, scrubs secrets from them and bounds
// the serialized form to MaxUpstreamErrorBytes (T-AUD-10). changed reports
// whether anything was dropped, scrubbed or truncated.
func SanitizeUpstreamError(raw json.RawMessage) (out json.RawMessage, changed bool) {
	if len(raw) == 0 {
		return nil, false
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return nil, true
	}
	rawType, rawCode, rawMsg := rawStringField(m["type"]), rawStringField(m["code"]), rawStringField(m["message"])
	sum := upstreamErrorSummary{
		Type:    redact.Scrub(rawType),
		Code:    redact.Scrub(rawCode),
		Message: redact.Scrub(rawMsg),
	}
	if len(m) != countNonEmpty(sum) || sum.Type != rawType || sum.Code != rawCode || sum.Message != rawMsg {
		changed = true
	}
	encoded, err := json.Marshal(sum)
	if err != nil {
		return nil, true
	}
	if len(encoded) > MaxUpstreamErrorBytes {
		changed = true
		// Shrink the message until the JSON fits (the envelope overhead is
		// accounted for by the overflow amount).
		overflow := len(encoded) - MaxUpstreamErrorBytes
		if maxMsg := len(sum.Message) - overflow - 1; maxMsg > 0 {
			sum.Message = truncateBytes(sum.Message, maxMsg)
		} else {
			sum.Message = ""
		}
		encoded, _ = json.Marshal(sum)
		if len(encoded) > MaxUpstreamErrorBytes {
			// type/code alone exceed the cap: keep only what fits by dropping
			// the message, then drop fields in reverse priority.
			sum.Message = ""
			encoded, _ = json.Marshal(sum)
			if len(encoded) > MaxUpstreamErrorBytes {
				sum.Code = ""
				encoded, _ = json.Marshal(sum)
			}
			if len(encoded) > MaxUpstreamErrorBytes {
				sum.Type = ""
				encoded, _ = json.Marshal(sum)
			}
			if len(encoded) > MaxUpstreamErrorBytes {
				return nil, true
			}
		}
	}
	if !changed && !bytes.Equal(encoded, raw) {
		// The original had extra formatting or key order; the canonical
		// sanitized form replaces it.
		changed = true
	}
	return json.RawMessage(encoded), changed
}

// rawStringField extracts a string field; non-string JSON values (e.g. a
// numeric upstream error code) are normalized to their text without quotes.
func rawStringField(r json.RawMessage) string {
	if len(r) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(r, &s); err == nil {
		return s
	}
	return strings.Trim(string(r), `" `)
}

func countNonEmpty(s upstreamErrorSummary) int {
	n := 0
	if s.Type != "" {
		n++
	}
	if s.Code != "" {
		n++
	}
	if s.Message != "" {
		n++
	}
	return n
}

func truncateBytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	// Cut on a UTF-8 rune boundary.
	for maxBytes > 0 && !utf8.RuneStart(s[maxBytes]) {
		maxBytes--
	}
	return s[:maxBytes]
}

// SanitizeText scrubs secrets from free-form text stored on call_records
// (error_message) or logged (T-AUD-10: redact.Scrub, never echoes upstream
// raw text).
func SanitizeText(s string) string {
	return redact.Scrub(s)
}

// ExtractUpstreamError extracts the whitelisted, scrubbed summary of an
// upstream Router error response body of the OpenAI shape
// (`{"error":{"type":"...","code":"...","message":"..."}}`) for
// call_records.upstream_error (T-AUD-10). Returns nil when body has no error
// object.
func ExtractUpstreamError(body []byte) json.RawMessage {
	if len(body) == 0 {
		return nil
	}
	var env struct {
		Error json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(body, &env); err != nil || len(env.Error) == 0 {
		return nil
	}
	// A string/primitive error is not a structured upstream error.
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(env.Error, &obj); err != nil || obj == nil {
		return nil
	}
	want := map[string]json.RawMessage{}
	for _, k := range []string{"type", "code", "message"} {
		if v, ok := obj[k]; ok {
			want[k] = v
		}
	}
	if len(want) == 0 {
		return nil
	}
	raw, err := json.Marshal(want)
	if err != nil {
		return nil
	}
	out, _ := SanitizeUpstreamError(raw)
	return out
}
