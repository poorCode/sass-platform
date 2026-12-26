package server_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/gateway/internal/config"
	"github.com/poorCode/sass-platform/backend/gateway/internal/server"
	"github.com/poorCode/sass-platform/backend/internal/obslog"
	"github.com/zeromicro/go-zero/core/logx"
	"github.com/zeromicro/go-zero/core/proc"
	"github.com/zeromicro/go-zero/core/service"
	"github.com/zeromicro/go-zero/rest"
)

// env is the HTTP test harness for the gateway server tests.
type env struct {
	t      *testing.T
	base   string
	client *http.Client
	cfg    config.Config
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	return port
}

func restConf(port int) rest.RestConf {
	lc := logx.LogConf{Mode: "console", Level: "error"}
	obslog.ApplyLogConf(&lc, "gateway-test")
	return rest.RestConf{
		ServiceConf: service.ServiceConf{
			Name: "gateway-test",
			Log:  lc,
		},
		Host: "127.0.0.1",
		Port: port,
	}
}

// startServer builds and starts a gateway server with the given config
// options and returns the harness.
func startServer(t *testing.T, opts ...func(*config.Config)) *env {
	t.Helper()
	port := freePort(t)
	c := config.Config{
		RestConf: restConf(port),
	}
	for _, opt := range opts {
		opt(&c)
	}
	srv := server.New(c, nil, nil)
	e := &env{t: t, cfg: c}
	startAndWait(t, srv, port, e)
	return e
}

// startAndWait starts srv in the background and blocks until the port
// accepts connections; e gets base/client set and the cleanup shuts it down.
func startAndWait(t *testing.T, srv *rest.Server, port int, e *env) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.Start()
	}()
	t.Cleanup(func() {
		proc.Shutdown()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
	})
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond); err == nil {
			_ = conn.Close()
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	e.base = "http://" + addr
	e.client = &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// do sends a request; body may be nil, []byte, string or a JSON-marshalable
// value.
func (e *env) do(method, path string, body any, headers map[string]string) *http.Response {
	e.t.Helper()
	var rdr io.Reader
	switch b := body.(type) {
	case nil:
	case []byte:
		rdr = bytes.NewReader(b)
	case string:
		rdr = strings.NewReader(b)
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			e.t.Fatal(err)
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, e.base+path, rdr)
	if err != nil {
		e.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		e.t.Fatalf("%s %s: %v", method, path, err)
	}
	return resp
}

// readBody reads and closes resp.Body.
func readBody(t *testing.T, resp *http.Response) []byte {
	t.Helper()
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return b
}

// errorEnvelope decodes the unified error envelope.
func errorEnvelope(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var v struct {
		Error map[string]any `json:"error"`
	}
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatalf("body is not the error envelope: %s (%v)", body, err)
	}
	if v.Error == nil {
		t.Fatalf("body missing error object: %s", body)
	}
	return v.Error
}

// T-GW-08 / T-GW-01: unknown paths return 404 not_found with the unified
// envelope, with an x-request-id header matching error.request_id.
func TestHTTP_NotFoundEnvelope(t *testing.T) {
	e := startServer(t)
	resp := e.do(http.MethodGet, "/v1/unknown", nil, nil)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (%s)", resp.StatusCode, body)
	}
	env := errorEnvelope(t, body)
	if env["code"] != "not_found" || env["type"] != "not_found_error" {
		t.Fatalf("envelope = %v", env)
	}
	rid := resp.Header.Get("x-request-id")
	if rid == "" {
		t.Fatal("x-request-id missing on 404")
	}
	if env["request_id"] != rid {
		t.Fatalf("error.request_id = %v, header x-request-id = %q", env["request_id"], rid)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("Content-Type = %q", ct)
	}
}

// T-GW-08: a known path with the wrong method returns 405 method_not_allowed
// with the unified envelope and x-request-id.
func TestHTTP_MethodNotAllowedEnvelope(t *testing.T) {
	e := startServer(t)
	resp := e.do(http.MethodPost, "/healthz", nil, nil)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405 (%s)", resp.StatusCode, body)
	}
	env := errorEnvelope(t, body)
	if env["code"] != "method_not_allowed" || env["type"] != "invalid_request_error" {
		t.Fatalf("envelope = %v", env)
	}
	if resp.Header.Get("x-request-id") == "" {
		t.Fatal("x-request-id missing on 405")
	}
}

// T-GW-11 (partial): /healthz reports liveness with 200.
func TestHTTP_Healthz(t *testing.T) {
	e := startServer(t)
	resp := e.do(http.MethodGet, "/healthz", nil, nil)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", resp.StatusCode, body)
	}
	var v map[string]string
	if err := json.Unmarshal(body, &v); err != nil || v["status"] != "ok" {
		t.Fatalf("body = %s (%v)", body, err)
	}
	if resp.Header.Get("x-request-id") == "" {
		t.Fatal("x-request-id missing on /healthz")
	}
}
