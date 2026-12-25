package httpmw_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/httpmw"
	"github.com/poorCode/sass-platform/backend/internal/reqid"
)

const siteOrigin = "https://console.example.com"

func csrfConfig(token string) httpmw.CSRFConfig {
	return httpmw.CSRFConfig{
		SiteOrigin: siteOrigin,
		ExpectedToken: func(r *http.Request) string {
			if r.Header.Get("X-Test-Session") == "none" {
				return ""
			}
			return token
		},
	}
}

func doCSRF(cfg httpmw.CSRFConfig, r *http.Request) *httptest.ResponseRecorder {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	rec := httptest.NewRecorder()
	cfg.Handler(next).ServeHTTP(rec, r)
	return rec
}

func newReq(method string) *http.Request {
	r := httptest.NewRequest(method, "/console/api/projects", nil)
	ctx := reqid.WithContext(r.Context(), "req_csrf")
	return r.WithContext(ctx)
}

func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var env struct {
		Error struct {
			Code      string `json:"code"`
			RequestID string `json:"request_id"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode error envelope %q: %v", rec.Body.String(), err)
	}
	return env.Error.Code
}

func TestCSRF_SafeMethodsPassWithoutChecks(t *testing.T) {
	t.Parallel()
	for _, m := range []string{http.MethodGet, http.MethodHead, http.MethodOptions} {
		rec := doCSRF(csrfConfig("tok"), newReq(m))
		if rec.Code != http.StatusOK {
			t.Errorf("%s: status = %d, want 200", m, rec.Code)
		}
	}
}

func TestCSRF_ValidTokenAndOriginPass(t *testing.T) {
	t.Parallel()
	for _, m := range []string{http.MethodPost, http.MethodPatch, http.MethodPut, http.MethodDelete} {
		r := newReq(m)
		r.Header.Set("Origin", siteOrigin)
		r.Header.Set("X-CSRF-Token", "tok")
		rec := doCSRF(csrfConfig("tok"), r)
		if rec.Code != http.StatusOK {
			t.Errorf("%s: status = %d, want 200 (body %s)", m, rec.Code, rec.Body.String())
		}
	}
}

func TestCSRF_RefererAcceptedWhenOriginAbsent(t *testing.T) {
	t.Parallel()
	r := newReq(http.MethodPost)
	r.Header.Set("Referer", siteOrigin+"/projects?x=1")
	r.Header.Set("X-CSRF-Token", "tok")
	if rec := doCSRF(csrfConfig("tok"), r); rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
}

func TestCSRF_RejectsBadTokenOrOrigin(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		method string
		origin string
		ref    string
		token  string
		expect bool
	}{
		{"missing token", http.MethodPost, siteOrigin, "", "", false},
		{"wrong token", http.MethodPost, siteOrigin, "", "wrong", false},
		{"missing origin and referer", http.MethodPost, "", "", "tok", false},
		{"wrong origin", http.MethodPost, "https://evil.example.com", "", "tok", false},
		{"wrong referer", http.MethodPost, "", "https://evil.example.com/projects", "tok", false},
		{"origin with different scheme", http.MethodPost, "http://console.example.com", "", "tok", false},
		{"origin with different port", http.MethodPost, "https://console.example.com:8443", "", "tok", false},
		{"subdomain spoof", http.MethodPost, "https://console.example.com.evil.com", "", "tok", false},
		{"delete without token", http.MethodDelete, siteOrigin, "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newReq(tc.method)
			if tc.origin != "" {
				r.Header.Set("Origin", tc.origin)
			}
			if tc.ref != "" {
				r.Header.Set("Referer", tc.ref)
			}
			if tc.token != "" {
				r.Header.Set("X-CSRF-Token", tc.token)
			}
			rec := doCSRF(csrfConfig("tok"), r)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403", rec.Code)
			}
			if code := errorCode(t, rec); code != "csrf_failed" {
				t.Fatalf("code = %q, want csrf_failed", code)
			}
		})
	}
}

func TestCSRF_NoExpectedTokenFails(t *testing.T) {
	t.Parallel()
	r := newReq(http.MethodPost)
	r.Header.Set("Origin", siteOrigin)
	r.Header.Set("X-CSRF-Token", "anything")
	rec := doCSRF(csrfConfig(""), r)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 when session has no CSRF token", rec.Code)
	}
}

func TestCSRF_ExemptPathsSkipChecks(t *testing.T) {
	t.Parallel()
	cfg := csrfConfig("tok")
	cfg.Exempt = func(r *http.Request) bool {
		switch r.URL.Path {
		case "/console/api/auth/login", "/console/api/auth/reset-password", "/console/api/client-errors":
			return true
		}
		return false
	}
	for _, path := range []string{"/console/api/auth/login", "/console/api/auth/reset-password", "/console/api/client-errors"} {
		r := httptest.NewRequest(http.MethodPost, path, nil)
		rec := doCSRF(cfg, r)
		if rec.Code != http.StatusOK {
			t.Errorf("exempt %s: status = %d, want 200", path, rec.Code)
		}
	}
	// Non-exempt path still fails.
	r := httptest.NewRequest(http.MethodPost, "/console/api/projects", nil)
	if rec := doCSRF(cfg, r); rec.Code != http.StatusForbidden {
		t.Errorf("non-exempt path: status = %d, want 403", rec.Code)
	}
}

func TestCSRF_FailureIncludesRequestID(t *testing.T) {
	t.Parallel()
	r := newReq(http.MethodPost)
	rec := doCSRF(csrfConfig("tok"), r)
	if !strings.Contains(rec.Body.String(), "req_csrf") {
		t.Fatalf("error body missing request_id: %s", rec.Body.String())
	}
}

func TestRequireJSON_RejectsNonJSONContentType(t *testing.T) {
	t.Parallel()
	cases := []struct {
		contentType string
		wantStatus  int
	}{
		{"application/json", http.StatusOK},
		{"application/json; charset=utf-8", http.StatusOK},
		{"application/x-www-form-urlencoded", http.StatusBadRequest},
		{"text/plain", http.StatusBadRequest},
		{"multipart/form-data; boundary=x", http.StatusBadRequest},
		{"application/jsonp", http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.contentType, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/console/api/projects", strings.NewReader(`{}`))
			if tc.contentType != "" {
				r.Header.Set("Content-Type", tc.contentType)
			}
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
			})
			rec := httptest.NewRecorder()
			httpmw.RequireJSON(next).ServeHTTP(rec, r)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body %s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.wantStatus != http.StatusOK {
				var env struct {
					Error struct {
						Code string `json:"code"`
					} `json:"error"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
					t.Fatalf("decode envelope: %v (%s)", err, rec.Body.String())
				}
				if env.Error.Code != "invalid_request" {
					t.Fatalf("code = %q, want invalid_request", env.Error.Code)
				}
			}
		})
	}
}

func TestRequireJSON_GETWithoutContentTypePasses(t *testing.T) {
	t.Parallel()
	r := httptest.NewRequest(http.MethodGet, "/console/api/projects", nil)
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	rec := httptest.NewRecorder()
	httpmw.RequireJSON(next).ServeHTTP(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want 200", rec.Code)
	}
}

func TestSecurityHeaders(t *testing.T) {
	t.Parallel()
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	rec := httptest.NewRecorder()
	httpmw.SecurityHeaders(next).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	want := map[string]string{
		"X-Content-Type-Options":  "nosniff",
		"Referrer-Policy":         "same-origin",
		"Content-Security-Policy": "frame-ancestors 'none'",
	}
	for k, v := range want {
		if got := rec.Header().Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
}

var _ = context.Background

func TestRequestID_SetsHeaderAndContextAndClientInfo(t *testing.T) {
	t.Parallel()
	var gotID string
	var gotInfo httpmw.ClientInfo
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotID = reqid.FromContext(r.Context())
		gotInfo = httpmw.ClientInfoFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	})
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	r.RemoteAddr = "10.0.0.5:1234"
	r.Header.Set("X-Forwarded-For", "203.0.113.9, 10.0.0.1")
	r.Header.Set("User-Agent", "test-agent")
	rec := httptest.NewRecorder()
	httpmw.RequestID(next).ServeHTTP(rec, r)

	hdr := rec.Header().Get("x-request-id")
	if hdr == "" || hdr != gotID {
		t.Fatalf("header x-request-id = %q, context id = %q", hdr, gotID)
	}
	if len(hdr) < 4 || hdr[:4] != "req_" {
		t.Fatalf("request id = %q, want req_ prefix", hdr)
	}
	if gotInfo.IP != "203.0.113.9" || gotInfo.UserAgent != "test-agent" {
		t.Fatalf("client info = %+v", gotInfo)
	}
}

func TestCSRF_DefaultExpectedTokenUsesContext(t *testing.T) {
	t.Parallel()
	cfg := httpmw.CSRFConfig{SiteOrigin: siteOrigin}
	r := newReq(http.MethodPost)
	r.Header.Set("Origin", siteOrigin)
	r.Header.Set("X-CSRF-Token", "ctx-token")
	r = r.WithContext(httpmw.WithCSRFToken(r.Context(), "ctx-token"))
	if rec := doCSRF(cfg, r); rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 with context CSRF token", rec.Code)
	}
	if got := httpmw.ContextCSRFToken(r); got != "ctx-token" {
		t.Fatalf("ContextCSRFToken = %q", got)
	}
}

func TestCSRF_SiteOriginEmptyOrInvalidFails(t *testing.T) {
	t.Parallel()
	for _, origin := range []string{"", "not-a-url", "console.example.com"} {
		cfg := httpmw.CSRFConfig{SiteOrigin: origin, ExpectedToken: func(*http.Request) string { return "tok" }}
		r := newReq(http.MethodPost)
		r.Header.Set("Origin", origin)
		r.Header.Set("X-CSRF-Token", "tok")
		if rec := doCSRF(cfg, r); rec.Code != http.StatusForbidden {
			t.Errorf("SiteOrigin %q: status = %d, want 403", origin, rec.Code)
		}
	}
}

func TestCSRF_NullOriginRejected(t *testing.T) {
	t.Parallel()
	r := newReq(http.MethodPost)
	r.Header.Set("Origin", "null")
	r.Header.Set("X-CSRF-Token", "tok")
	if rec := doCSRF(csrfConfig("tok"), r); rec.Code != http.StatusForbidden {
		t.Fatalf("Origin: null status = %d, want 403", rec.Code)
	}
}

func TestSecurityHeadersAndJSONEnvelopeUseApperror(t *testing.T) {
	t.Parallel()
	// RequireJSON with no request ID still emits the envelope with null request_id.
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("{}"))
	r.Header.Set("Content-Type", "text/plain")
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	rec := httptest.NewRecorder()
	httpmw.RequireJSON(next).ServeHTTP(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"request_id":null`) {
		t.Fatalf("envelope missing null request_id: %s", rec.Body.String())
	}
}

func TestRequireJSON_WriteWithoutContentTypeAndBodyIsRejected(t *testing.T) {
	t.Parallel()
	// A POST with a body but no Content-Type is rejected: only JSON is accepted.
	r := httptest.NewRequest(http.MethodPost, "/console/api/projects", strings.NewReader(`{"name":"x"}`))
	r.Header.Del("Content-Type")
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	rec := httptest.NewRecorder()
	httpmw.RequireJSON(next).ServeHTTP(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST body without Content-Type: status = %d, want 400", rec.Code)
	}

	// A bodyless DELETE without Content-Type passes.
	r = httptest.NewRequest(http.MethodDelete, "/console/api/projects/prj_1", nil)
	r.ContentLength = 0
	rec = httptest.NewRecorder()
	httpmw.RequireJSON(next).ServeHTTP(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("bodyless DELETE: status = %d, want 200", rec.Code)
	}
}
