package clientinfo_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/clientinfo"
)

func req(xff, remoteAddr string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	r.RemoteAddr = remoteAddr
	if xff != "" {
		r.Header.Set("X-Forwarded-For", xff)
	}
	return r
}

// T-AUD-04: client IP extraction (X-Forwarded-For leftmost valid / RemoteAddr) and UA truncation.
func TestClientIP_TakesLeftmostValidXFFEntry(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		xff  string
		want string
	}{
		{"single", "203.0.113.10", "203.0.113.10"},
		{"chain uses leftmost", "203.0.113.10, 10.0.0.1, 10.0.0.2", "203.0.113.10"},
		{"spaces trimmed", "  203.0.113.10 , 10.0.0.1", "203.0.113.10"},
		{"ipv6", "2001:db8::1, 10.0.0.1", "2001:db8::1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := clientinfo.ClientIP(req(tc.xff, "10.0.0.99:1234"))
			if got != tc.want {
				t.Fatalf("ClientIP = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestClientIP_InvalidXFFFallsBackToRemoteAddr(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		xff  string
		ra   string
		want string
	}{
		{"empty xff", "", "198.51.100.7:5555", "198.51.100.7"},
		{"invalid xff", "garbage", "198.51.100.7:5555", "198.51.100.7"},
		{"invalid leftmost uses first valid later entry", "garbage, 203.0.113.20", "198.51.100.7:5555", "203.0.113.20"},
		{"all invalid", "a, b", "198.51.100.7:5555", "198.51.100.7"},
		{"ipv6 remote", "", "[2001:db8::7]:4321", "2001:db8::7"},
		{"remote without port", "", "198.51.100.8", "198.51.100.8"},
		{"empty remote", "", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := clientinfo.ClientIP(req(tc.xff, tc.ra)); got != tc.want {
				t.Fatalf("ClientIP = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestClientIP_FirstValidEntryWhenLeftmostInvalid(t *testing.T) {
	t.Parallel()
	if got := clientinfo.ClientIP(req("not-an-ip, 203.0.113.10, 10.0.0.1", "10.0.0.99:1234")); got != "203.0.113.10" {
		t.Fatalf("ClientIP = %q, want first valid XFF entry 203.0.113.10", got)
	}
}

func TestTruncateUserAgent(t *testing.T) {
	t.Parallel()
	if got := clientinfo.TruncateUserAgent("Mozilla/5.0"); got != "Mozilla/5.0" {
		t.Fatalf("TruncateUserAgent short = %q", got)
	}
	exact := strings.Repeat("a", 512)
	if got := clientinfo.TruncateUserAgent(exact); got != exact {
		t.Fatalf("TruncateUserAgent(512 bytes) changed the value (len=%d)", len(got))
	}
	long := strings.Repeat("b", 600)
	got := clientinfo.TruncateUserAgent(long)
	if len(got) != 512 {
		t.Fatalf("TruncateUserAgent(600) len = %d, want 512", len(got))
	}
	// Multi-byte input must not split a UTF-8 rune or exceed 512 bytes.
	multi := strings.Repeat("中", 200) // 600 bytes
	got = clientinfo.TruncateUserAgent(multi)
	if len(got) > 512 {
		t.Fatalf("TruncateUserAgent(multibyte) len = %d > 512", len(got))
	}
	if !strings.HasPrefix(multi, got) {
		t.Fatalf("TruncateUserAgent(multibyte) is not a prefix of the input")
	}
}

func TestRequestInfo_FromRequest(t *testing.T) {
	t.Parallel()
	r := req("203.0.113.10, 10.0.0.1", "10.0.0.99:1234")
	r.Header.Set("User-Agent", strings.Repeat("u", 600))
	ip, ua := clientinfo.FromRequest(r)
	if ip != "203.0.113.10" {
		t.Fatalf("ip = %q", ip)
	}
	if len(ua) != 512 {
		t.Fatalf("ua len = %d, want 512", len(ua))
	}
}

func TestClientIP_NilRequestAndMalformedEntries(t *testing.T) {
	t.Parallel()
	if got := clientinfo.ClientIP(nil); got != "" {
		t.Fatalf("ClientIP(nil) = %q, want empty", got)
	}
	// XFF with empty entries and an ip:port entry picks the first valid IP.
	if got := clientinfo.ClientIP(req(" , , 203.0.113.30:5555 , 10.0.0.1", "10.0.0.99:1234")); got != "203.0.113.30" {
		t.Fatalf("ClientIP = %q, want 203.0.113.30", got)
	}
	// RemoteAddr with a malformed host falls back to empty.
	if got := clientinfo.ClientIP(req("", "not-an-ip:1234")); got != "" {
		t.Fatalf("ClientIP(bad remote) = %q, want empty", got)
	}
	if ip, ua := clientinfo.FromRequest(nil); ip != "" || ua != "" {
		t.Fatalf("FromRequest(nil) = (%q, %q)", ip, ua)
	}
}
