// Package ids generates the platform's prefixed ULID identifiers
// (`req_`, `org_`, `prj_`, `key_`, `usr_`, `mem_`, `inv_`, `mdl_`, `mpx_`,
// `aev_`, `oae_`, `opu_`, `prt_`, ...).
//
// The generator is an injectable function (docs/operations/testing-strategy.md
// §2.3): production uses Real (crypto-random, monotonic ULIDs); unit tests use
// NewSequence for deterministic, monotonically increasing IDs. Integration and
// E2E tests use Real, never fixed IDs.
package ids

import (
	"bytes"
	"encoding/binary"
	"sync"
	"time"

	"github.com/oklog/ulid/v2"
)

// Generator produces a prefixed ULID, e.g. Generator("req_") -> "req_01H...".
type Generator func(prefix string) string

// Real is the production generator: a real ULID from crypto/rand with the
// process-wide monotonic entropy source.
func Real(prefix string) string {
	return prefix + ulid.Make().String()
}

// NewSequence returns a deterministic generator for unit tests. Every call
// returns prefix + a 26-character ULID with the fixed timestamp start and a
// monotonically increasing entropy counter, so IDs are unique, sortable and
// reproducible. Safe for concurrent use.
func NewSequence(start time.Time) Generator {
	var mu sync.Mutex
	var n uint64
	ms := ulid.Timestamp(start.UTC())
	return func(prefix string) string {
		mu.Lock()
		defer mu.Unlock()
		n++
		var entropy [10]byte
		binary.BigEndian.PutUint64(entropy[2:], n)
		id := ulid.MustNew(ms, bytes.NewReader(entropy[:]))
		return prefix + id.String()
	}
}
