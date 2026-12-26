package reqid_test

import (
	"context"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/reqid"
)

var fixedTime = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func TestWithContext_AndFromContext(t *testing.T) {
	t.Parallel()
	if got := reqid.FromContext(context.Background()); got != "" {
		t.Fatalf("FromContext(empty) = %q, want empty", got)
	}
	id := ids.NewSequence(fixedTime)("req_")
	ctx := reqid.WithContext(context.Background(), id)
	if got := reqid.FromContext(ctx); got != id {
		t.Fatalf("FromContext = %q, want %q", got, id)
	}
}

func TestNew_GeneratesRequestIDWithPrefix(t *testing.T) {
	orig := reqid.New
	defer func() { reqid.New = orig }()
	reqid.New = ids.NewSequence(fixedTime)

	id := reqid.NewRequest()
	if len(id) != len("req_")+26 || id[:4] != "req_" {
		t.Fatalf("NewRequest() = %q, want req_ + 26-char ULID", id)
	}
}

func TestHeaderConstants(t *testing.T) {
	t.Parallel()
	if reqid.HeaderRequestID != "x-request-id" {
		t.Fatalf("HeaderRequestID = %q", reqid.HeaderRequestID)
	}
	if reqid.HeaderClientRequestID != "X-Client-Request-Id" {
		t.Fatalf("HeaderClientRequestID = %q", reqid.HeaderClientRequestID)
	}
}

func TestFromContext_NilContextReturnsEmpty(t *testing.T) {
	t.Parallel()
	//nolint:staticcheck // testing the nil-context guard
	if got := reqid.FromContext(nil); got != "" {
		t.Fatalf("FromContext(nil) = %q, want empty", got)
	}
}

func TestNewRequest_FallsBackToRealWhenNewIsNil(t *testing.T) {
	// Not parallel: swaps the package-level reqid.New seam.
	orig := reqid.New
	defer func() { reqid.New = orig }()
	reqid.New = nil
	got := reqid.NewRequest()
	if len(got) != 4+26 || got[:4] != "req_" {
		t.Fatalf("NewRequest with nil New = %q, want req_ + ULID", got)
	}
}
