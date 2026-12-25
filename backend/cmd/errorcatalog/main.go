// Command errorcatalog generates the v1 error catalog Go source from
// docs/api/v1-contract.md §5.2 and verifies the checked-in file is in sync
// (T-OBS-04).
//
// Usage (from backend/):
//
//	go run ./cmd/errorcatalog -in ../docs/api/v1-contract.md -out internal/errorcatalog/catalog_gen.go
//	go run ./cmd/errorcatalog -check -in ../docs/api/v1-contract.md -out internal/errorcatalog/catalog_gen.go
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
	check := flag.Bool("check", false, "verify the output file is up to date instead of writing it")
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
}
