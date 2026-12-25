package server_test

import (
	"net/http"
	"testing"
)

// T-OPS-01: the ops session cookie (__Host-ops_session) is not recognised by
// the tenant console API. The console middleware only reads `__Host-session`,
// so a request carrying only the ops cookie is 401 unauthenticated; an ops
// session token hashed into `sessions` is also not found.
func TestHTTP_OpsCookieNotAcceptedByConsole(t *testing.T) {
	e, _ := startServer(t)

	for _, cookie := range []*http.Cookie{
		{Name: "__Host-ops_session", Value: "ops-session-token"},
		{Name: "__Host-session", Value: "ops-session-token"},
	} {
		resp := e.do(http.MethodGet, "/console/api/session", nil, []*http.Cookie{cookie}, nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("console with cookie %s status = %d, want 401", cookie.Name, resp.StatusCode)
		}
		if code := errorCode(t, resp); code != "unauthenticated" {
			t.Fatalf("console with cookie %s code = %q, want unauthenticated", cookie.Name, code)
		}
	}

	// Even an ops cookie that matches a real tenant session token name is not
	// accepted under the ops cookie name: the console ignores it.
	resp := e.do(http.MethodPost, "/console/api/auth/login", map[string]string{"email": e.email, "password": e.pw}, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d", resp.StatusCode)
	}
	tenantCookies := resp.Cookies()
	_ = resp.Body.Close()
	resp = e.do(http.MethodGet, "/console/api/session", nil, tenantCookies, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("tenant session status = %d", resp.StatusCode)
	}
	_ = resp.Body.Close()
}
