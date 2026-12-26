package redact_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/redact"
)

// T-OBS-01: log scrubbing + logx.Sensitive redaction of credentials/tokens/PII.
func TestScrub_ReplacesSensitivePatterns(t *testing.T) {
	t.Parallel()
	apiKey := "sk-" + strings.Repeat("A", 43)
	cases := []struct {
		name string
		in   string
		// wantSubstr is a string that must NOT appear in the scrubbed output.
		mustNotContain []string
		mustContain    []string
	}{
		{
			name:           "api key",
			in:             "Authorization failed for key " + apiKey + " on project",
			mustNotContain: []string{apiKey},
			mustContain:    []string{redact.Placeholder},
		},
		{
			name:           "bearer token",
			in:             "header Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.payload.sig sent",
			mustNotContain: []string{"eyJhbGciOiJIUzI1NiJ9", "Bearer eyJ"},
			mustContain:    []string{redact.Placeholder},
		},
		{
			name:           "cookie header",
			in:             "Cookie: __Host-session=abc123def456; other=value",
			mustNotContain: []string{"abc123def456"},
			mustContain:    []string{redact.Placeholder},
		},
		{
			name:           "set-cookie header",
			in:             "Set-Cookie: __Host-session=xyz789; Path=/; HttpOnly",
			mustNotContain: []string{"xyz789"},
			mustContain:    []string{redact.Placeholder},
		},
		{
			name:           "password field",
			in:             `{"email":"a@example.com","password":"hunter2-very-secret"}`,
			mustNotContain: []string{"hunter2-very-secret"},
			mustContain:    []string{redact.Placeholder},
		},
		{
			name:           "json password with space",
			in:             `{"password": "hunter2-very-secret"}`,
			mustNotContain: []string{"hunter2-very-secret"},
			mustContain:    []string{redact.Placeholder},
		},
		{
			name:           "x-csrf-token",
			in:             "X-CSRF-Token: csrf-value-123456",
			mustNotContain: []string{"csrf-value-123456"},
			mustContain:    []string{redact.Placeholder},
		},
		{
			name:           "invite token query param",
			in:             "GET /invite/AbCdEf1234567890123456789012345678901234 HTTP/1.1",
			mustNotContain: []string{"AbCdEf1234567890123456789012345678901234"},
			mustContain:    []string{redact.Placeholder},
		},
		{
			name:           "reset token path",
			in:             "GET /reset/AbCdEf1234567890123456789012345678901234 HTTP/1.1",
			mustNotContain: []string{"AbCdEf1234567890123456789012345678901234"},
			mustContain:    []string{redact.Placeholder},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := redact.Scrub(tc.in)
			for _, banned := range tc.mustNotContain {
				if strings.Contains(got, banned) {
					t.Errorf("Scrub(%q) still contains %q: %q", tc.in, banned, got)
				}
			}
			for _, want := range tc.mustContain {
				if !strings.Contains(got, want) {
					t.Errorf("Scrub(%q) missing %q: %q", tc.in, want, got)
				}
			}
		})
	}
}

func TestScrub_LeavesOrdinaryTextAlone(t *testing.T) {
	t.Parallel()
	cases := []string{
		"hello world",
		"model gpt-x returned 429 after 12ms",
		"request req_01HZY4V7CQ3G8K5N2M9T1R6S5B",
		"GET /v1/models?limit=10 HTTP/1.1",
		`{"route":"/keys","message":"TypeError: cannot read property"}`,
		"api key sk-…abcd", // masked display form, not a raw secret
	}
	for _, in := range cases {
		if got := redact.Scrub(in); got != in {
			t.Errorf("Scrub(%q) = %q, want unchanged", in, got)
		}
	}
}

func TestScrub_EmptyAndIdempotent(t *testing.T) {
	t.Parallel()
	if got := redact.Scrub(""); got != "" {
		t.Fatalf("Scrub(\"\") = %q", got)
	}
	in := "Authorization: Bearer abc.def.ghi password=topsecret"
	once := redact.Scrub(in)
	if twice := redact.Scrub(once); twice != once {
		t.Fatalf("Scrub not idempotent: %q vs %q", once, twice)
	}
}

func TestScrubMap(t *testing.T) {
	t.Parallel()
	in := map[string]any{
		"route":    "/v1/chat/completions",
		"stack":    "Error at Authorization: Bearer abc.def.ghi",
		"password": "plain-text-password",
		"nested":   map[string]any{"token": "raw-token-value"},
	}
	out := redact.ScrubMap(in)
	if out["route"] != "/v1/chat/completions" {
		t.Errorf("route changed: %v", out["route"])
	}
	for k, v := range out {
		s := v.(string)
		for _, banned := range []string{"abc.def.ghi", "plain-text-password"} {
			if strings.Contains(s, banned) {
				t.Errorf("ScrubMap left secret %q in key %q: %q", banned, k, s)
			}
		}
	}
	// The original map is not mutated.
	if in["password"] != "plain-text-password" {
		t.Error("ScrubMap mutated its input")
	}
}

func TestSensitive_MaskSensitive(t *testing.T) {
	t.Parallel()
	s := redact.Sensitive("Bearer secret-token-123")
	if got := s.MaskSensitive(); got != redact.Placeholder {
		t.Fatalf("MaskSensitive() = %v, want %q", got, redact.Placeholder)
	}
	if s.String() != redact.Placeholder {
		t.Fatalf("String() = %q, want %q", s.String(), redact.Placeholder)
	}
	// Sensitive implements logx.Sensitive.
	if _, ok := any(s).(interface{ MaskSensitive() any }); !ok {
		t.Fatal("Sensitive does not implement MaskSensitive() any")
	}
	if got := redact.Sensitive("").MaskSensitive(); got != "" {
		t.Fatalf("empty Sensitive masked to %v, want empty", got)
	}
}

func TestScrubHeader(t *testing.T) {
	t.Parallel()
	out := redact.ScrubHeader("Cookie", "__Host-session=abc123; theme=light")
	if strings.Contains(out, "abc123") {
		t.Fatalf("ScrubHeader(Cookie) leaked: %q", out)
	}
	if got := redact.ScrubHeader("X-Request-Id", "req_01ABC"); got != "req_01ABC" {
		t.Fatalf("ScrubHeader(X-Request-Id) = %q", got)
	}
}

func TestSensitive_GoStringAndFormat(t *testing.T) {
	t.Parallel()
	s := redact.Sensitive("sk-secret-value")
	if got := s.GoString(); got != redact.Placeholder {
		t.Fatalf("GoString() = %q", got)
	}
	if got := fmt.Sprintf("%v %s %#v", s, s, s); strings.Contains(got, "secret") {
		t.Fatalf("formatting Sensitive leaked the secret: %q", got)
	}
}

func TestScrubMap_HandlesNonStringAndSensitiveValues(t *testing.T) {
	t.Parallel()
	in := map[string]any{
		"count":  3,
		"nested": map[string]any{"api_key": "raw", "ok": "value"},
		"sens":   redact.Sensitive("secret-value"),
		"bearer": "Authorization: Bearer xyz",
		"empty":  "",
	}
	out := redact.ScrubMap(in)
	if out["count"] != 3 {
		t.Errorf("non-string value changed: %v", out["count"])
	}
	if out["sens"] != redact.Placeholder {
		t.Errorf("Sensitive value = %v, want placeholder", out["sens"])
	}
	if strings.Contains(out["nested"].(string), "raw") {
		t.Errorf("nested sensitive key leaked: %v", out["nested"])
	}
	if out["bearer"] != "Authorization: "+redact.Placeholder {
		t.Errorf("bearer = %q", out["bearer"])
	}
	if out["empty"] != "" {
		t.Errorf("empty string changed: %q", out["empty"])
	}
}

func TestScrubHeader_EmptyCredentialHeader(t *testing.T) {
	t.Parallel()
	if got := redact.ScrubHeader("Authorization", ""); got != "" {
		t.Fatalf("ScrubHeader(Authorization, \"\") = %q, want empty", got)
	}
	if got := redact.ScrubHeader("X-CSRF-Token", "abc"); got != redact.Placeholder {
		t.Fatalf("ScrubHeader(X-CSRF-Token) = %q", got)
	}
}

func TestScrub_FormEncodedAndBareToken(t *testing.T) {
	t.Parallel()
	if got := redact.Scrub("password=&x=1"); !strings.Contains(got, "password="+redact.Placeholder) {
		t.Errorf("empty password value not scrubbed: %q", got)
	}
	if got := redact.Scrub(`{"token":""}`); !strings.Contains(got, redact.Placeholder) {
		t.Errorf("empty token value not scrubbed: %q", got)
	}
}

func TestScrubMap_KeepsTokenCountMetrics(t *testing.T) {
	t.Parallel()
	in := map[string]any{
		"input_tokens":      10,
		"total_tokens":      30,
		"max_output_tokens": 4096,
		"tokenizer":         "bytes_over_4",
		"token":             "secret-token-value",
		"access_token":      "secret-access",
	}
	out := redact.ScrubMap(in)
	if out["input_tokens"] != 10 || out["total_tokens"] != 30 || out["max_output_tokens"] != 4096 {
		t.Errorf("token count metrics were redacted: %v", out)
	}
	if out["tokenizer"] != "bytes_over_4" {
		t.Errorf("tokenizer redacted: %v", out["tokenizer"])
	}
	if out["token"] != redact.Placeholder || out["access_token"] != redact.Placeholder {
		t.Errorf("token fields not redacted: %v / %v", out["token"], out["access_token"])
	}
}

func TestScrub_LeavesClientRequestIDIntact(t *testing.T) {
	t.Parallel()
	in := "X-Client-Request-Id: trace-abc-123"
	if got := redact.Scrub(in); got != in {
		t.Fatalf("Scrub(%q) = %q, want unchanged", in, got)
	}
}
