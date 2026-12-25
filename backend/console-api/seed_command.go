// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/poorCode/sass-platform/backend/console-api/internal/seed"
)

// runSeed implements the test-only `console-api seed` subcommand
// (docs/operations/testing-strategy.md §6). It is reachable only through the
// explicit subcommand — never from the server's default behaviour — and writes
// deterministic fixtures for the E2E web tests. The database DSN comes from
// -database-url, then DATABASE_URL, then TEST_DATABASE_URL; a missing database
// is created and migrated first.
func runSeed(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("seed", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dsn := fs.String("database-url", "", "PostgreSQL DSN (default: $DATABASE_URL then $TEST_DATABASE_URL)")
	suffix := fs.String("suffix", "", "unique run suffix for resource names/IDs (default: random)")
	pw := fs.String("password", seed.DefaultPassword, "password for seeded accounts")
	siteOrigin := fs.String("site-origin", "", "console site origin for invite links (e.g. http://127.0.0.1:3200)")
	out := fs.String("out", "", "write the seed result JSON to this file")
	catalogPath := fs.String("catalog", "", "model catalog YAML path (default: configs/models.yaml)")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	url := *dsn
	if url == "" {
		url = os.Getenv("DATABASE_URL")
	}
	if url == "" {
		url = os.Getenv("TEST_DATABASE_URL")
	}
	if url == "" {
		fmt.Fprintln(stderr, "seed: database URL is required (pass -database-url or set DATABASE_URL / TEST_DATABASE_URL)")
		return 1
	}

	res, err := seed.Run(context.Background(), seed.Options{
		DatabaseURL: url,
		Suffix:      *suffix,
		Password:    *pw,
		SiteOrigin:  *siteOrigin,
		OutPath:     *out,
		CatalogPath: *catalogPath,
	})
	if err != nil {
		fmt.Fprintf(stderr, "seed: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "seeded %s (org %s, owner %s, project %s)\n", res.Suffix, res.OrgID, res.Owner.Email, res.Project.ID)
	if *out != "" {
		fmt.Fprintf(stdout, "seed result written to %s\n", *out)
	}
	return 0
}
