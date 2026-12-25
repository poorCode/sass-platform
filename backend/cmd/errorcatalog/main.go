// Command errorcatalog generates the v1 error catalog from
// docs/api/v1-contract.md §5.2 and verifies the checked-in files are in sync
// (T-OBS-04).
//
// Two outputs share one source of truth (the contract table):
//
//   - the Go package data consumed by the backend (internal/errorcatalog/catalog_gen.go);
//   - the JSON data consumed by the web console (/docs error table and the
//     call-record detail, web/src/lib/error-catalog.json).
//
// Usage (from backend/):
//
//	go run ./cmd/errorcatalog -in ../docs/api/v1-contract.md -out internal/errorcatalog/catalog_gen.go -json-out ../web/src/lib/error-catalog.json
//	go run ./cmd/errorcatalog -check -in ../docs/api/v1-contract.md -out internal/errorcatalog/catalog_gen.go -json-out ../web/src/lib/error-catalog.json
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/poorCode/sass-platform/backend/internal/errorcatalog/cataloggen"
)

func main() {
	in := flag.String("in", "../docs/api/v1-contract.md", "path to docs/api/v1-contract.md")
	out := flag.String("out", "internal/errorcatalog/catalog_gen.go", "path of the generated Go file")
	jsonOut := flag.String("json-out", "../web/src/lib/error-catalog.json", "path of the generated JSON file for the web console (empty to skip)")
	check := flag.Bool("check", false, "verify the output files are up to date instead of writing them")
	flag.Parse()

	doc, err := os.ReadFile(*in)
	if err != nil {
		fmt.Fprintf(os.Stderr, "errorcatalog: read %s: %v\n", *in, err)
		os.Exit(1)
	}

	if *check {
		if err := cataloggen.Verify(string(doc), *out); err != nil {
			fmt.Fprintf(os.Stderr, "errorcatalog: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("errorcatalog: %s is up to date\n", *out)
		if *jsonOut != "" {
			if err := cataloggen.VerifyJSON(string(doc), *jsonOut); err != nil {
				fmt.Fprintf(os.Stderr, "errorcatalog: %v\n", err)
				os.Exit(1)
			}
			fmt.Printf("errorcatalog: %s is up to date\n", *jsonOut)
		}
		return
	}

	entries, err := cataloggen.ParseV1(doc)
	if err != nil {
		fmt.Fprintf(os.Stderr, "errorcatalog: %v\n", err)
		os.Exit(1)
	}
	src, err := cataloggen.GenerateGo(entries)
	if err != nil {
		fmt.Fprintf(os.Stderr, "errorcatalog: %v\n", err)
		os.Exit(1)
	}
	if err := os.WriteFile(*out, src, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "errorcatalog: write %s: %v\n", *out, err)
		os.Exit(1)
	}
	fmt.Printf("errorcatalog: wrote %s (%d entries)\n", *out, len(entries))

	if *jsonOut != "" {
		js, err := cataloggen.GenerateJSON(entries)
		if err != nil {
			fmt.Fprintf(os.Stderr, "errorcatalog: %v\n", err)
			os.Exit(1)
		}
		if err := os.WriteFile(*jsonOut, js, 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "errorcatalog: write %s: %v\n", *jsonOut, err)
			os.Exit(1)
		}
		fmt.Printf("errorcatalog: wrote %s (%d entries)\n", *jsonOut, len(entries))
	}
}
