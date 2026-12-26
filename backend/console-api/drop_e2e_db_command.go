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

// runDropE2EDB implements the test-only `console-api drop-e2e-db` subcommand.
// The E2E harness (web/scripts/e2e-backend.mjs) creates a dedicated database
// per run (sass_platform_e2e_*); this drops it on shutdown so repeated local
// runs do not fill the shared Postgres. Guards mirror `seed`: never against
// production, never a non-local host (unless SEED_ALLOW=1), and only names
// matching the E2E prefix.
func runDropE2EDB(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("drop-e2e-db", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dsn := fs.String("database-url", "", "PostgreSQL DSN of the E2E database (default: $DATABASE_URL then $TEST_DATABASE_URL)")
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
		fmt.Fprintln(stderr, "drop-e2e-db: database URL is required (pass -database-url or set DATABASE_URL / TEST_DATABASE_URL)")
		return 1
	}

	if err := seed.DropE2EDatabase(context.Background(), url); err != nil {
		fmt.Fprintf(stderr, "drop-e2e-db: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, "dropped E2E database")
	return 0
}
