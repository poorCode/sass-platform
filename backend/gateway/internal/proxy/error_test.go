package proxy_test

import (
	"testing"

	"github.com/poorCode/sass-platform/backend/gateway/internal/proxy"
)

// T-GW-07 / data-plane-gateway §10: upstream error mapping table.
func TestMapUpstreamStatus(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		status     int
		body       string
		retryAfter string
		wantStatus int
		wantCode   string
		wantType   string
		wantParam  string
		wantRetry  int
	}{
		{
			name: "400 known platform code preserved", status: 400,
			body:       `{"error":{"message":"too long","type":"invalid_request_error","param":"messages","code":"context_length_exceeded"}}`,
			wantStatus: 400, wantCode: "context_length_exceeded", wantType: "invalid_request_error", wantParam: "messages",
		},
		{
			name: "400 unsupported_parameter preserved", status: 400,
			body:       `{"error":{"message":"no","type":"invalid_request_error","param":"tools","code":"unsupported_parameter"}}`,
			wantStatus: 400, wantCode: "unsupported_parameter", wantType: "invalid_request_error", wantParam: "tools",
		},
		{
			name: "400 unknown code becomes invalid_request", status: 400,
			body:       `{"error":{"message":"vendor blew up","type":"invalid_request_error","param":"temperature","code":"some_vendor_error"}}`,
			wantStatus: 400, wantCode: "invalid_request", wantType: "invalid_request_error", wantParam: "temperature",
		},
		{
			name: "401 becomes upstream_error", status: 401,
			body:       `{"error":{"message":"bad router token","code":"invalid_api_key"}}`,
			wantStatus: 502, wantCode: "upstream_error", wantType: "upstream_error",
		},
		{
			name: "403 becomes upstream_error", status: 403,
			body:       `{"error":{"message":"forbidden"}}`,
			wantStatus: 502, wantCode: "upstream_error", wantType: "upstream_error",
		},
		{
			name: "404 becomes upstream_error", status: 404,
			body:       `{"error":{"message":"not found"}}`,
			wantStatus: 502, wantCode: "upstream_error", wantType: "upstream_error",
		},
		{
			name: "429 becomes 503 with retry-after passthrough", status: 429,
			body: `{"error":{"message":"rate limited"}}`, retryAfter: "2",
			wantStatus: 503, wantCode: "service_unavailable", wantType: "service_unavailable_error", wantRetry: 2,
		},
		{
			name: "429 without retry-after defaults to 1", status: 429,
			body:       `{"error":{"message":"rate limited"}}`,
			wantStatus: 503, wantCode: "service_unavailable", wantType: "service_unavailable_error", wantRetry: 1,
		},
		{
			name: "500 becomes 502", status: 500,
			body:       `{"error":{"message":"boom"}}`,
			wantStatus: 502, wantCode: "upstream_error", wantType: "upstream_error",
		},
		{
			name: "502 becomes 502", status: 502,
			body:       `{"error":{"message":"bad gateway"}}`,
			wantStatus: 502, wantCode: "upstream_error", wantType: "upstream_error",
		},
		{
			name: "503 becomes 503 with x-should-retry", status: 503,
			body:       `{"error":{"message":"unavailable"}}`,
			wantStatus: 503, wantCode: "service_unavailable", wantType: "service_unavailable_error",
		},
		{
			name: "504 becomes upstream_timeout", status: 504,
			body:       `{"error":{"message":"timeout"}}`,
			wantStatus: 504, wantCode: "upstream_timeout", wantType: "upstream_timeout",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := proxy.MapUpstreamStatus(tc.status, []byte(tc.body), tc.retryAfter)
			if e.Status != tc.wantStatus || e.Code != tc.wantCode || e.Type != tc.wantType {
				t.Fatalf("got %d %s %s, want %d %s %s", e.Status, e.Code, e.Type, tc.wantStatus, tc.wantCode, tc.wantType)
			}
			if tc.wantParam != "" {
				if e.Param == nil || *e.Param != tc.wantParam {
					t.Fatalf("param = %v, want %q", e.Param, tc.wantParam)
				}
			}
			if tc.wantRetry > 0 {
				if e.RetryAfter != tc.wantRetry {
					t.Fatalf("RetryAfter = %d, want %d", e.RetryAfter, tc.wantRetry)
				}
				if e.Headers["x-should-retry"] != "true" {
					t.Fatalf("headers = %v", e.Headers)
				}
			}
			if tc.status == 503 && e.Headers["x-should-retry"] != "true" {
				t.Fatalf("503 headers = %v, want x-should-retry true", e.Headers)
			}
			// v1-contract §6: upstream 400 mappings are 4xx -> x-should-retry false.
			if tc.wantStatus == 400 && e.Headers["x-should-retry"] != "false" {
				t.Fatalf("400 headers = %v, want x-should-retry false", e.Headers)
			}
			// Upstream message must never leak.
			if e.Message == "vendor blew up" || e.Message == "bad router token" {
				t.Fatalf("upstream message leaked: %q", e.Message)
			}
		})
	}
}

// T-GW-03 / T-GW-07: mid-stream Router error frames map to the platform error
// with known 400 codes preserved, timeout-shaped errors to upstream_timeout,
// everything else to upstream_error; upstream messages never leak.
func TestMapStreamErrorFrame(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, body string
		wantCode   string
		wantStatus int
		wantParam  string
	}{
		{"timeout code", `{"error":{"message":"upstream timed out","type":"upstream_timeout","code":"upstream_timeout"}}`, "upstream_timeout", 504, ""},
		{"upstream_error", `{"error":{"message":"upstream stream failed","type":"upstream_error","code":"upstream_error"}}`, "upstream_error", 502, ""},
		{"unknown code becomes upstream_error", `{"error":{"message":"vendor detail","code":"some_vendor_error"}}`, "upstream_error", 502, ""},
		{"context_length_exceeded preserved", `{"error":{"message":"too long","type":"invalid_request_error","param":"messages","code":"context_length_exceeded"}}`, "context_length_exceeded", 400, "messages"},
		{"unsupported_parameter preserved", `{"error":{"message":"no","param":"tools","code":"unsupported_parameter"}}`, "unsupported_parameter", 400, "tools"},
		{"malformed frame becomes upstream_error", `not json`, "upstream_error", 502, ""},
	}
	for _, tc := range cases {
		e := proxy.MapStreamErrorFrame([]byte(tc.body))
		if e.Code != tc.wantCode || e.Status != tc.wantStatus {
			t.Errorf("%s: got %d %s, want %d %s", tc.name, e.Status, e.Code, tc.wantStatus, tc.wantCode)
		}
		if tc.wantParam != "" && (e.Param == nil || *e.Param != tc.wantParam) {
			t.Errorf("%s: param = %v, want %q", tc.name, e.Param, tc.wantParam)
		}
		if e.Message == "upstream timed out" || e.Message == "upstream stream failed" || e.Message == "vendor detail" {
			t.Errorf("%s: upstream message leaked: %q", tc.name, e.Message)
		}
	}
}
