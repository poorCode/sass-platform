package tracing_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/poorCode/sass-platform/backend/gateway/internal/tracing"
)

var traceparentRe = regexp.MustCompile(`^00-[0-9a-f]{32}-[0-9a-f]{16}-[0-9a-f]{2}$`)

func TestTraceparent_GeneratesValid(t *testing.T) {
	t.Parallel()
	tp := tracing.Traceparent("")
	if !traceparentRe.MatchString(tp) {
		t.Fatalf("traceparent = %q, want valid W3C format", tp)
	}
	if !strings.HasSuffix(tp, "-01") {
		t.Fatalf("traceparent flags = %q, want 01", tp)
	}
	if strings.HasPrefix(tp, "00-00000000000000000000000000000000-") {
		t.Fatal("all-zero trace id")
	}
	if tp2 := tracing.Traceparent(""); tp2 == tp {
		t.Fatal("two calls produced the same traceparent")
	}
}

func TestTraceparent_KeepsIncomingTraceIDWithNewSpan(t *testing.T) {
	t.Parallel()
	in := "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-00"
	tp := tracing.Traceparent(in)
	if !traceparentRe.MatchString(tp) {
		t.Fatalf("traceparent = %q", tp)
	}
	parts := strings.Split(tp, "-")
	if parts[1] != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Fatalf("trace id not preserved: %q", tp)
	}
	if parts[2] == "00f067aa0ba902b7" {
		t.Fatalf("span id should be fresh: %q", tp)
	}
	if parts[3] != "00" {
		t.Fatalf("flags not preserved: %q", tp)
	}
}

func TestTraceparent_InvalidIncomingIgnored(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{
		"garbage",
		"01-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01", // version not 00
		"00-00000000000000000000000000000000-00f067aa0ba902b7-01", // zero trace id
		"00-4bf92f3577b34da6a3ce929d0e0e4736-0000000000000000-01", // zero span id
		"00-4BF92F3577B34DA6A3CE929D0E0E4736-00f067aa0ba902b7-01", // uppercase
	} {
		tp := tracing.Traceparent(bad)
		if !traceparentRe.MatchString(tp) || strings.Contains(tp, "4bf92f3577b34da6a3ce929d0e0e4736") && !strings.HasPrefix(bad, "00-4b") {
			t.Fatalf("invalid %q produced %q", bad, tp)
		}
	}
}
