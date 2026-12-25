package metering_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/metering"
)

const testAPIKey = "sk-SECRETSECRETSECRETSECRETSECRETSECRET1234"

// T-AUD-10: upstream_error keeps only whitelisted keys (type, code, message),
// message truncated to <= 1KB, total <= 1KB, scrubbed of secrets.
func TestSanitizeUpstreamError_WhitelistTruncateAndScrub(t *testing.T) {
	raw := []byte(`{
		"type": "upstream_error",
		"code": "context_length_exceeded",
		"message": "bad Authorization: Bearer abc.def.ghi key ` + testAPIKey + ` Cookie: session=raw",
		"headers": {"Authorization": "Bearer leaked"},
		"body": "request payload with secrets",
		"stack": "internal stack trace"
	}`)
	out, changed := metering.SanitizeUpstreamError(raw)
	if !changed {
		t.Fatal("expected changed=true")
	}
	if len(out) > 1024 {
		t.Fatalf("upstream_error length %d > 1024", len(out))
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("invalid JSON: %v (%s)", err, out)
	}
	for k := range m {
		switch k {
		case "type", "code", "message":
		default:
			t.Fatalf("non-whitelisted key %q in %s", k, out)
		}
	}
	if m["type"] != "upstream_error" || m["code"] != "context_length_exceeded" {
		t.Fatalf("type/code lost: %v", m)
	}
	msg := m["message"].(string)
	if strings.Contains(msg, "abc.def.ghi") || strings.Contains(msg, testAPIKey) || strings.Contains(msg, "session=raw") {
		t.Fatalf("secrets leaked: %q", msg)
	}
	if !strings.Contains(msg, "REDACTED") {
		t.Fatalf("expected redaction marker in %q", msg)
	}
}

func TestSanitizeUpstreamError_LongMessageTruncated(t *testing.T) {
	big := strings.Repeat("x", 5000)
	out, _ := metering.SanitizeUpstreamError([]byte(`{"type":"t","code":"c","message":"` + big + `"}`))
	if len(out) > 1024 {
		t.Fatalf("len = %d > 1024", len(out))
	}
	var m map[string]string
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if len(m["message"]) > 1024 {
		t.Fatalf("message len = %d", len(m["message"]))
	}
	if m["type"] != "t" || m["code"] != "c" {
		t.Fatalf("type/code lost: %v", m)
	}
}

func TestSanitizeUpstreamError_InvalidOrEmpty(t *testing.T) {
	for _, raw := range [][]byte{nil, []byte(""), []byte("not json"), []byte(`[1,2,3]`), []byte(`"str"`)} {
		out, _ := metering.SanitizeUpstreamError(raw)
		if len(out) > 1024 {
			t.Fatalf("len = %d", len(out))
		}
		if len(out) > 0 {
			var m map[string]any
			if err := json.Unmarshal(out, &m); err != nil {
				t.Fatalf("output not a JSON object: %q", out)
			}
			for k := range m {
				if k != "type" && k != "code" && k != "message" {
					t.Fatalf("key %q leaked from %q", k, raw)
				}
			}
		}
	}
}

func TestSanitizeText_ScrubsSecrets(t *testing.T) {
	in := "invalid Authorization: Bearer abc.def key " + testAPIKey + " Cookie: a=b"
	out := metering.SanitizeText(in)
	if strings.Contains(out, "abc.def") || strings.Contains(out, testAPIKey) || strings.Contains(out, "a=b") {
		t.Fatalf("secret leaked: %q", out)
	}
	if !strings.Contains(out, "[REDACTED]") {
		t.Fatalf("no placeholder: %q", out)
	}
	// Idempotent.
	if metering.SanitizeText(out) != out {
		t.Fatalf("not idempotent: %q", metering.SanitizeText(out))
	}
}

func TestNormalizeEvent_SetsSnapshotAndSanitizes(t *testing.T) {
	badMsg := "Authorization: Bearer tok123"
	ev := metering.Event{
		CallRecord: metering.CallRecord{
			RequestID:     "req_n",
			ErrorMessage:  &badMsg,
			UpstreamError: []byte(`{"type":"t","message":"sk-12345678901234567890"}`),
		},
		UsageEvent: &metering.UsageEvent{
			RequestID: "req_n", InputTokens: 3, OutputTokens: 4, TotalTokens: 7,
		},
	}
	got := metering.NormalizeEvent(ev)
	if got.UsageEvent.Status != metering.StatusSuccess {
		t.Fatalf("status = %q", got.UsageEvent.Status)
	}
	if !got.CallRecord.Metered || got.CallRecord.TokenSnapshot == nil || got.CallRecord.TokenSnapshot.TotalTokens != 7 {
		t.Fatalf("snapshot/metered = %+v", got.CallRecord)
	}
	if strings.Contains(*got.CallRecord.ErrorMessage, "tok123") {
		t.Fatalf("error_message not scrubbed: %q", *got.CallRecord.ErrorMessage)
	}
	if strings.Contains(string(got.CallRecord.UpstreamError), "sk-12345678901234567890") {
		t.Fatalf("upstream_error not scrubbed: %s", got.CallRecord.UpstreamError)
	}
	// Unmetered event clears snapshot and Metered.
	un := metering.NormalizeEvent(metering.Event{CallRecord: metering.CallRecord{RequestID: "req_u", Metered: true}})
	if un.CallRecord.Metered || un.CallRecord.TokenSnapshot != nil {
		t.Fatalf("unmetered not normalized: %+v", un.CallRecord)
	}
}

func TestExtractUpstreamError_EnvelopeWhitelistAndScrub(t *testing.T) {
	body := []byte(`{"error":{"type":"authentication_error","code":"invalid_api_key","message":"bad Bearer abc.def key ` + testAPIKey + `","param":null,"headers":{"Authorization":"Bearer xyz"}}}`)
	out := metering.ExtractUpstreamError(body)
	if len(out) == 0 || len(out) > 1024 {
		t.Fatalf("out = %q (len %d)", out, len(out))
	}
	var m map[string]string
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if m["type"] != "authentication_error" || m["code"] != "invalid_api_key" {
		t.Fatalf("type/code = %v", m)
	}
	for k := range m {
		if k != "type" && k != "code" && k != "message" {
			t.Fatalf("key %q leaked", k)
		}
	}
	if strings.Contains(m["message"], "abc.def") || strings.Contains(m["message"], testAPIKey) || strings.Contains(m["message"], "xyz") {
		t.Fatalf("secret leaked: %q", m["message"])
	}
	if out := metering.ExtractUpstreamError([]byte(`{"error":"plain string"}`)); out != nil {
		t.Fatalf("plain error string extracted: %s", out)
	}
	if out := metering.ExtractUpstreamError([]byte(`not json`)); out != nil {
		t.Fatalf("invalid json extracted: %s", out)
	}
	if out := metering.ExtractUpstreamError(nil); out != nil {
		t.Fatalf("nil extracted: %s", out)
	}
}

// SanitizeUpstreamError handles numeric code, missing fields, UTF-8 truncation
// boundaries and huge type/code values.
func TestSanitizeUpstreamError_EdgeCases(t *testing.T) {
	// Numeric code becomes its text.
	out, changed := metering.SanitizeUpstreamError([]byte(`{"type":"t","code":429,"message":"m"}`))
	if !changed {
		t.Fatal("numeric code should count as changed (canonicalized)")
	}
	var m map[string]string
	if err := json.Unmarshal(out, &m); err != nil || m["code"] != "429" {
		t.Fatalf("numeric code = %s (%v)", out, err)
	}
	// Multi-byte message truncation stays valid UTF-8 and within 1KB.
	big := strings.Repeat("中", 2000)
	out, _ = metering.SanitizeUpstreamError([]byte(`{"type":"t","message":"` + big + `"}`))
	if len(out) > 1024 {
		t.Fatalf("len = %d", len(out))
	}
	if !json.Valid(out) {
		t.Fatalf("invalid JSON after truncation")
	}
	var m2 map[string]string
	_ = json.Unmarshal(out, &m2)
	for _, r := range m2["message"] {
		if r == '\uFFFD' {
			t.Fatalf("truncation split a UTF-8 rune")
		}
	}
	// type/code alone exceed 1KB: message dropped, then code/type dropped to
	// fit.
	huge := strings.Repeat("y", 2000)
	out, _ = metering.SanitizeUpstreamError([]byte(`{"type":"` + huge + `","code":"c","message":"m"}`))
	if len(out) > 1024 {
		t.Fatalf("len = %d", len(out))
	}
	if !json.Valid(out) || string(out) != "{}" {
		t.Fatalf("huge type = %s", out)
	}
	// Only message too long: shrinks message but keeps type/code.
	out, _ = metering.SanitizeUpstreamError([]byte(`{"type":"t","code":"c","message":"` + huge + `"}`))
	if len(out) > 1024 || !json.Valid(out) {
		t.Fatalf("out len = %d valid=%v", len(out), json.Valid(out))
	}
	var m3 map[string]string
	_ = json.Unmarshal(out, &m3)
	if m3["type"] != "t" || m3["code"] != "c" {
		t.Fatalf("type/code lost: %v", m3)
	}
	// Empty object → changed, "{}".
	out, _ = metering.SanitizeUpstreamError([]byte(`{}`))
	if string(out) != "{}" {
		t.Fatalf("empty object = %s", out)
	}
	// Already-canonical whitelisted input is not changed.
	out, changed = metering.SanitizeUpstreamError([]byte(`{"type":"t","code":"c","message":"m"}`))
	if changed || string(out) != `{"type":"t","code":"c","message":"m"}` {
		t.Fatalf("canonical = %s changed=%v", out, changed)
	}
}

func TestSanitizeUpstreamError_TruncateSmallCaps(t *testing.T) {
	// Direct edge of truncateBytes via a tiny message cap isn't exported; use
	// a message that exactly fills the cap minus envelope.
	msg := strings.Repeat("a", 1000)
	out, _ := metering.SanitizeUpstreamError([]byte(`{"type":"t","code":"c","message":"` + msg + `"}`))
	if len(out) > 1024 {
		t.Fatalf("len = %d", len(out))
	}
	// Non-object JSON array → nil, changed.
	if out, changed := metering.SanitizeUpstreamError([]byte(`[1,2]`)); out != nil || !changed {
		t.Fatalf("array = %s %v", out, changed)
	}
}
