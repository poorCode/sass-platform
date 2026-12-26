// Package errorcatalog holds the error-catalog data used by the console /docs
// error table and the call-record detail (docs/operations/observability.md
// §7.1, T-OBS-04). The data is generated from docs/api/v1-contract.md §5.2:
// the contract is the source of truth, this catalog is its presentation
// (code -> Chinese description, suggested action, retryability).
//
// Regenerate after editing the contract table:
//
//	go run ./cmd/errorcatalog -in ../docs/api/v1-contract.md -out internal/errorcatalog/catalog_gen.go
package errorcatalog

import "github.com/poorCode/sass-platform/backend/internal/errorcatalog/cataloggen"

// GeneratedFile is the generated Go source file checked into this package.
const GeneratedFile = "catalog_gen.go"

// Entry is one row of the v1 error code table.
type Entry = cataloggen.Entry

// Lookup returns the catalog entry for code among the generated v1 entries.
func Lookup(code string) (Entry, bool) {
	for _, e := range v1Entries {
		if e.Code == code {
			return e, true
		}
	}
	return Entry{}, false
}

// All returns a copy of the generated v1 entries in contract order.
func All() []Entry {
	out := make([]Entry, len(v1Entries))
	copy(out, v1Entries)
	return out
}
