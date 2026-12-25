package ids_test

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/ids"
)

var ulidPattern = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)

func TestReal_ProducesPrefixedULID(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{}
	for i := 0; i < 100; i++ {
		id := ids.Real("req_")
		if !strings.HasPrefix(id, "req_") {
			t.Fatalf("id = %q, want req_ prefix", id)
		}
		if body := strings.TrimPrefix(id, "req_"); !ulidPattern.MatchString(body) {
			t.Fatalf("id body %q is not a 26-char Crockford base32 ULID", body)
		}
		if seen[id] {
			t.Fatalf("duplicate id %q", id)
		}
		seen[id] = true
	}
}

func TestSequence_IsDeterministicAndMonotonic(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	a := ids.NewSequence(start)
	b := ids.NewSequence(start)
	first := a("req_")
	second := a("req_")
	if first != b("req_") || second != b("req_") {
		t.Fatalf("sequence generators diverge: %q/%q vs %q/%q", first, second, b("req_"), b("req_"))
	}
	if !strings.HasPrefix(first, "req_") || !ulidPattern.MatchString(strings.TrimPrefix(first, "req_")) {
		t.Fatalf("sequence id %q is not req_ + ULID", first)
	}
	if first == second {
		t.Fatalf("sequence produced the same id twice: %q", first)
	}
	// Later IDs sort after earlier ones (monotonic).
	if !(first[len("req_"):] < second[len("req_"):]) {
		t.Fatalf("sequence not monotonic: %q then %q", first, second)
	}
	// Different prefixes share the same underlying sequence value.
	if got := ids.NewSequence(start)("org_"); got != "org_"+strings.TrimPrefix(first, "req_") {
		t.Fatalf("prefix changes sequence: %q vs %q", got, first)
	}
}

func TestSequence_ConcurrentCallsProduceUniqueIDs(t *testing.T) {
	t.Parallel()
	gen := ids.NewSequence(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	const workers = 8
	const perWorker = 50
	ch := make(chan string, workers*perWorker)
	for w := 0; w < workers; w++ {
		go func() {
			for i := 0; i < perWorker; i++ {
				ch <- gen("req_")
			}
		}()
	}
	seen := map[string]bool{}
	for i := 0; i < workers*perWorker; i++ {
		id := <-ch
		if seen[id] {
			t.Fatalf("duplicate id from concurrent sequence: %q", id)
		}
		seen[id] = true
	}
}
