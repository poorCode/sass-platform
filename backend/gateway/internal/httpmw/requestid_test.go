package httpmw_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/poorCode/sass-platform/backend/gateway/internal/httpmw"
	"github.com/poorCode/sass-platform/backend/internal/reqid"
)

// T-GW-01: x-request-id is generated before downstream handlers and stored in
// context.
func TestRequestID_GeneratesAndStores(t *testing.T) {
	t.Parallel()
	var gotCtx, gotHeader string
	h := httpmw.RequestID(func(w http.ResponseWriter, r *http.Request) {
		gotCtx = reqid.FromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	})
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/v1/models", nil))

	gotHeader = rec.Header().Get("x-request-id")
	if !strings.HasPrefix(gotHeader, "req_") || len(gotHeader) != len("req_")+26 {
		t.Fatalf("x-request-id = %q, want req_ + 26-char ULID", gotHeader)
	}
	if gotCtx != gotHeader {
		t.Fatalf("context request id = %q, header = %q", gotCtx, gotHeader)
	}
}

// T-GW-01: x-request-id remains present on error responses written by
// apperror.Write.
func TestRequestID_PresentOnErrorResponses(t *testing.T) {
	t.Parallel()
	h := httpmw.RequestID(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "denied", http.StatusUnauthorized)
	})
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	if rec.Header().Get("x-request-id") == "" {
		t.Fatal("x-request-id missing on error response")
	}
}

func TestValidClientRequestID(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		v    string
		want bool
	}{
		{"empty", "", true},
		{"ascii", "my-client-id_123-abc", true},
		{"max length", strings.Repeat("a", 512), true},
		{"too long", strings.Repeat("a", 513), false},
		{"non-ascii", "abc\u00e9", false},
		{"control char", "abc\ndef", false},
		{"tab", "abc\tdef", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := httpmw.ValidClientRequestID(tc.v); got != tc.want {
				t.Fatalf("ValidClientRequestID(%q) = %v, want %v", tc.v, got, tc.want)
			}
		})
	}
}

// T-GW-01: a valid X-Client-Request-Id is echoed; an invalid one is reported
// as invalid and not echoed.
func TestClientRequestID_EchoAndReject(t *testing.T) {
	t.Parallel()
	t.Run("valid echoed", func(t *testing.T) {
		t.Parallel()
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set(reqid.HeaderClientRequestID, "client-abc-1")
		rec := httptest.NewRecorder()
		got, ok := httpmw.ClientRequestID(rec, r)
		if !ok || got != "client-abc-1" {
			t.Fatalf("ClientRequestID = %q, %v", got, ok)
		}
		if rec.Header().Get(reqid.HeaderClientRequestID) != "client-abc-1" {
			t.Fatalf("response header = %q", rec.Header().Get(reqid.HeaderClientRequestID))
		}
	})
	t.Run("absent allowed", func(t *testing.T) {
		t.Parallel()
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		rec := httptest.NewRecorder()
		got, ok := httpmw.ClientRequestID(rec, r)
		if !ok || got != "" {
			t.Fatalf("ClientRequestID = %q, %v", got, ok)
		}
		if rec.Header().Get(reqid.HeaderClientRequestID) != "" {
			t.Fatal("absent header must not be echoed")
		}
	})
	t.Run("invalid rejected", func(t *testing.T) {
		t.Parallel()
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set(reqid.HeaderClientRequestID, strings.Repeat("x", 513))
		rec := httptest.NewRecorder()
		if _, ok := httpmw.ClientRequestID(rec, r); ok {
			t.Fatal("oversized X-Client-Request-Id accepted")
		}
		if rec.Header().Get(reqid.HeaderClientRequestID) != "" {
			t.Fatal("invalid header must not be echoed")
		}
	})
}

// deployment.md §6.2: a hopped request (X-Canary-Hop: 1) adopts the stable
// gateway's propagated X-Request-Id so the client's x-request-id matches the
// canary CallRecord; normal requests never adopt a client-supplied value.
func TestRequestID_AdoptsPropagatedCanaryRequestIDOnlyOnHop(t *testing.T) {
	t.Parallel()
	rid := "req_01JZZZZZZZZZZZZZZZZZZZZZZZ"
	run := func(headers map[string]string) string {
		var got string
		h := httpmw.RequestID(func(w http.ResponseWriter, r *http.Request) {
			got = reqid.FromContext(r.Context())
			w.WriteHeader(http.StatusOK)
		})
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h(rec, req)
		if rec.Header().Get("x-request-id") != got {
			t.Fatalf("header = %q, context = %q", rec.Header().Get("x-request-id"), got)
		}
		return got
	}
	if got := run(map[string]string{"X-Canary-Hop": "1", "X-Request-Id": rid}); got != rid {
		t.Fatalf("hopped request id = %q, want %q", got, rid)
	}
	if got := run(map[string]string{"X-Request-Id": rid}); got == rid {
		t.Fatal("non-hopped request must not adopt X-Request-Id")
	}
	for _, bad := range []string{"", "req_short", "req_" + strings.Repeat("a", 26), "other_" + strings.Repeat("A", 26)} {
		if got := run(map[string]string{"X-Canary-Hop": "1", "X-Request-Id": bad}); !strings.HasPrefix(got, "req_") || got == bad || len(got) != len(rid) {
			t.Fatalf("malformed propagated id %q -> %q", bad, got)
		}
	}
}
