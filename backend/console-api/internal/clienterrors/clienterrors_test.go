package clienterrors_test

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/poorCode/sass-platform/backend/console-api/internal/clienterrors"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/redact"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

func TestValidate_WhitelistSizeCapsAndRoute(t *testing.T) {
	t.Parallel()
	r, err := clienterrors.Validate("/keys", "boom", "at x (app.js:1)", "req_1", "Mozilla/5.0")
	if err != nil {
		t.Fatal(err)
	}
	if r.Route != "/keys" || r.Message != "boom" || r.Stack != "at x (app.js:1)" || r.RequestID != "req_1" || r.UserAgent != "Mozilla/5.0" {
		t.Fatalf("report = %+v", r)
	}
	cases := []struct {
		name                           string
		route, message, stack, req, ua string
		param                          string
	}{
		{"empty route", "", "m", "", "", "", "route"},
		{"absolute url", "https://evil.example/keys", "m", "", "", "", "route"},
		{"http url", "http://evil.example", "m", "", "", "", "route"},
		{"protocol relative", "//evil.example/keys", "m", "", "", "", "route"},
		{"no leading slash", "keys", "m", "", "", "", "route"},
		{"route with newline", "/keys\nX", "m", "", "", "", "route"},
		{"route with backslash", "/keys\\evil", "m", "", "", "", "route"},
		{"empty message", "/keys", "", "", "", "", "message"},
		{"message > 1KB", "/keys", strings.Repeat("a", 1025), "", "", "", "message"},
		{"stack > 8KB", "/keys", "m", strings.Repeat("s", 8193), "", "", "stack"},
		{"request_id too long", "/keys", "m", "", strings.Repeat("r", 129), "", "request_id"},
	}
	for _, tc := range cases {
		_, err := clienterrors.Validate(tc.route, tc.message, tc.stack, tc.req, tc.ua)
		var aerr *apperror.Error
		if !errors.As(err, &aerr) || aerr.Code != "validation_failed" || aerr.Param == nil || *aerr.Param != tc.param {
			t.Errorf("%s: err = %v, want validation_failed param=%s", tc.name, err, tc.param)
		}
	}
	// Boundaries accepted exactly at cap; UA over 512 is truncated (not rejected).
	if _, err := clienterrors.Validate("/keys", strings.Repeat("a", 1024), strings.Repeat("s", 8192), "", ""); err != nil {
		t.Errorf("exact caps rejected: %v", err)
	}
	r, err = clienterrors.Validate("/keys", "m", "", "", strings.Repeat("u", 600))
	if err != nil || len(r.UserAgent) != 512 {
		t.Errorf("long UA = %d err=%v, want truncated 512", len(r.UserAgent), err)
	}
}

func TestSubmit_ScrubsLogsNeverStoresIPAndRateLimits(t *testing.T) {
	t.Parallel()
	rds := redis.MustNewRedis(redis.RedisConf{Host: dbtest.RedisAddr(), Type: "node"})
	svc := clienterrors.NewService(rds)
	svc.RateLimit = 2
	var accepted int
	svc.OnAccepted = func() { accepted++ }
	var logged []map[string]any
	svc.Log = func(_ context.Context, fields map[string]any) {
		logged = append(logged, fields)
	}
	// Unique per-run IP so the shared Redis counter never collides with a
	// previous run's key.
	uniq := strings.ToLower(ids.Real("ce"))
	var b strings.Builder
	for i := 0; i < len(uniq) && b.Len() < 3; i++ {
		if uniq[i] >= '0' && uniq[i] <= '9' || uniq[i] >= 'a' && uniq[i] <= 'z' {
			b.WriteByte(uniq[i])
		}
	}
	ip := "198.51.100." + strconv.Itoa(1+int(b.String()[0])%200) + "." + b.String()
	ok, err := svc.Submit(context.Background(), ip, clienterrors.Report{
		Route:     "/keys",
		Message:   "failed: Bearer super-secret-token sk-" + strings.Repeat("A", 43) + " password=hunter2",
		Stack:     "Error: cookie: session=abc at app.js",
		UserAgent: "Mozilla/5.0",
	})
	if err != nil || !ok {
		t.Fatalf("submit ok=%v err=%v", ok, err)
	}
	// Second accepted, third rate-limited with Retry-After.
	t.Cleanup(func() { _, _ = rds.DelCtx(context.Background(), "ratelimit:client-errors:ip:"+ip) })
	if ok, err := svc.Submit(context.Background(), ip, clienterrors.Report{Route: "/keys", Message: "m2"}); err != nil || !ok {
		t.Fatalf("second submit ok=%v err=%v", ok, err)
	}
	_, err = svc.Submit(context.Background(), ip, clienterrors.Report{Route: "/keys", Message: "m3"})
	var aerr *apperror.Error
	if !errors.As(err, &aerr) || aerr.Code != "too_many_attempts" || aerr.RetryAfter < 1 {
		t.Fatalf("third submit err = %v, want too_many_attempts with RetryAfter", err)
	}
	// Logged fields are scrubbed, whitelisted only, and never include the IP.
	if len(logged) != 2 {
		t.Fatalf("logged %d reports, want 2", len(logged))
	}
	first := logged[0]
	for _, forbidden := range []string{"sk-", "super-secret-token", "hunter2", "session=abc"} {
		for k, v := range first {
			if s, ok := v.(string); ok && strings.Contains(s, forbidden) {
				t.Errorf("logged field %s leaks %q: %q", k, forbidden, s)
			}
		}
	}
	for k := range first {
		switch k {
		case "route", "message", "stack", "client_request_id", "user_agent":
		default:
			t.Errorf("unexpected logged field %q", k)
		}
	}
	if strings.Contains(first["message"].(string), "[REDACTED]") == false {
		t.Errorf("message not scrubbed: %q", first["message"])
	}
	if first["route"] != "/keys" || first["user_agent"] != "Mozilla/5.0" {
		t.Errorf("fields = %+v", first)
	}
	for k, v := range first {
		if s, ok := v.(string); ok && s == ip {
			t.Errorf("IP leaked in field %s", k)
		}
	}
	// Report counter increments for accepted reports only.
	if got := svc.ReportCount(); got != 2 {
		t.Errorf("ReportCount = %d, want 2", got)
	}
	// OnAccepted hook feeds the client-errors metric for accepted reports only.
	if accepted != 2 {
		t.Errorf("OnAccepted calls = %d, want 2", accepted)
	}
	// Redact placeholder is used for scrubbed content.
	if !strings.Contains(first["stack"].(string), redact.Placeholder) {
		t.Errorf("stack not scrubbed: %q", first["stack"])
	}
}

func TestSubmit_RedisFailureFailsOpen(t *testing.T) {
	t.Parallel()
	// Without Redis (unavailable) the rate limiter fails open: submit still
	// succeeds and logs the report.
	svc := clienterrors.NewService(nil)
	svc.Log = func(context.Context, map[string]any) {}
	if ok, err := svc.Submit(context.Background(), "203.0.113.5", clienterrors.Report{Route: "/", Message: "x"}); err != nil || !ok {
		t.Fatalf("fail-open submit ok=%v err=%v", ok, err)
	}
}

func TestSubmit_DefaultLoggerAndUTF8Truncation(t *testing.T) {
	// Exercises the default logx report sink with a valid report and a
	// multi-byte UA truncation boundary.
	svc := clienterrors.NewService(nil)
	if ok, err := svc.Submit(context.Background(), "", clienterrors.Report{Route: "/logs?request_id=req_1", Message: "boom", Stack: "at app.js:1"}); err != nil || !ok {
		t.Fatalf("default logger submit ok=%v err=%v", ok, err)
	}
	// Multi-byte UA: 256 two-byte runes = 512 bytes exactly -> kept; 257 -> cut on rune boundary.
	ua256 := strings.Repeat("é", 256)
	r, err := clienterrors.Validate("/keys", "m", "", "", ua256)
	if err != nil || len(r.UserAgent) != 512 {
		t.Fatalf("exact 512-byte UA: len=%d err=%v", len(r.UserAgent), err)
	}
	ua257 := ua256 + "é"
	r, err = clienterrors.Validate("/keys", "m", "", "", ua257)
	if err != nil || len(r.UserAgent) != 512 || !utf8.ValidString(r.UserAgent) {
		t.Fatalf("513-byte UA truncated to len=%d valid=%v err=%v", len(r.UserAgent), utf8.ValidString(r.UserAgent), err)
	}
}
