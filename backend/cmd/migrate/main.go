// Command migrate runs database migrations, the initial catalog seed and the
// monthly partition maintenance job.
//
// Subcommands:
//
//	migrate       apply all pending SQL migrations (idempotent; serialised by an
//	              advisory lock, suitable as a Helm pre-upgrade hook)
//	seed-catalog  import configs/models.yaml into models/model_prices and write
//	              system-attributed ops_audit_events (-f overrides the path)
//	partition     provision the current and next month partitions and drop
//	              expired ones (the job body carried by the usage unit)
//
// The database DSN comes from -dsn, then DATABASE_URL, then TEST_DATABASE_URL
// (local Compose default). See docs/operations/deployment.md §7.
package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" database/sql driver
	"github.com/poorCode/sass-platform/backend/internal/catalog"
	"github.com/poorCode/sass-platform/backend/internal/partition"
	"github.com/poorCode/sass-platform/backend/migrations"
)

const (
	defaultSeedPath = "configs/models.yaml"
	// seedPathFromBackend is used when the command runs from backend/ (make
	// migrate, go test) and configs/models.yaml sits at the repository root.
	seedPathFromBackend = "../configs/models.yaml"
)

func main() {
	dsn, args := extractDSN(os.Args[1:])
	os.Exit(run(args, dsn, os.Stdout, os.Stderr))
}

// extractDSN removes the global -dsn flag from args and returns its value.
func extractDSN(args []string) (string, []string) {
	dsn := ""
	rest := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "-dsn" || args[i] == "--dsn":
			if i+1 < len(args) {
				i++
				dsn = args[i]
			}
		case strings.HasPrefix(args[i], "-dsn="):
			dsn = strings.TrimPrefix(args[i], "-dsn=")
		case strings.HasPrefix(args[i], "--dsn="):
			dsn = strings.TrimPrefix(args[i], "--dsn=")
		default:
			rest = append(rest, args[i])
		}
	}
	return dsn, rest
}

// run executes the subcommand in args and returns the process exit code.
// dsn overrides the DATABASE_URL / TEST_DATABASE_URL environment lookup.
func run(args []string, dsn string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: migrate <migrate|seed-catalog|partition> [flags]")
		return 2
	}
	sub := args[0]
	rest := args[1:]

	if dsn == "" {
		dsn = databaseURL()
	}

	switch sub {
	case "migrate":
		return runMigrate(dsn, stdout, stderr)
	case "seed-catalog":
		return runSeedCatalog(dsn, rest, stdout, stderr)
	case "partition":
		return runPartition(dsn, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown subcommand %q\nusage: migrate <migrate|seed-catalog|partition> [flags]\n", sub)
		return 2
	}
}

func databaseURL() string {
	if v := os.Getenv("DATABASE_URL"); v != "" {
		return v
	}
	if v := os.Getenv("TEST_DATABASE_URL"); v != "" {
		return v
	}
	return ""
}

// requireDSN reports the missing-DSN error and returns ok=false when dsn is
// empty. subcommand names the caller in the message.
func requireDSN(subcommand, dsn string, stderr io.Writer) bool {
	if dsn != "" {
		return true
	}
	fmt.Fprintf(stderr, "%s: DATABASE_URL is not set (pass -dsn or set DATABASE_URL / TEST_DATABASE_URL)\n", subcommand)
	return false
}

// openDB opens a pgx connection pool for dsn.
func openDB(dsn string) (*sql.DB, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	return db, nil
}

func runMigrate(dsn string, stdout, stderr io.Writer) int {
	if !requireDSN("migrate", dsn, stderr) {
		return 1
	}
	before, _, err := migrations.Version(dsn)
	if err != nil {
		fmt.Fprintf(stderr, "migrate: read version: %v\n", err)
		return 1
	}
	if err := migrations.Up(dsn); err != nil {
		fmt.Fprintf(stderr, "migrate: apply migrations: %v\n", err)
		return 1
	}
	after, dirty, err := migrations.Version(dsn)
	if err != nil {
		fmt.Fprintf(stderr, "migrate: read version: %v\n", err)
		return 1
	}
	if after == before && !dirty {
		fmt.Fprintf(stdout, "migrations up to date at version %d\n", after)
		return 0
	}
	fmt.Fprintf(stdout, "migrated to version %d\n", after)
	return 0
}

func runSeedCatalog(dsn string, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("seed-catalog", flag.ContinueOnError)
	flags.SetOutput(stderr)
	path := flags.String("f", "", "path to the catalog seed YAML (default: configs/models.yaml)")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if !requireDSN("seed-catalog", dsn, stderr) {
		return 1
	}

	seedPath := *path
	if seedPath == "" {
		seedPath = resolveSeedPath()
	}
	entries, err := catalog.LoadFile(seedPath)
	if err != nil {
		fmt.Fprintf(stderr, "seed-catalog: %v\n", err)
		return 1
	}

	db, err := openDB(dsn)
	if err != nil {
		fmt.Fprintf(stderr, "seed-catalog: %v\n", err)
		return 1
	}
	defer db.Close()

	res, err := catalog.Seed(context.Background(), db, entries)
	if err != nil {
		fmt.Fprintf(stderr, "seed-catalog: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "seed-catalog: %d models created, %d models skipped, %d prices created\n",
		res.ModelsCreated, res.ModelsSkipped, res.PricesCreated)
	return 0
}

// resolveSeedPath prefers configs/models.yaml relative to the working
// directory (repository root or container image), falling back to
// ../configs/models.yaml when run from backend/.
func resolveSeedPath() string {
	if _, err := os.Stat(defaultSeedPath); err == nil {
		return defaultSeedPath
	}
	return seedPathFromBackend
}

func runPartition(dsn string, stdout, stderr io.Writer) int {
	if !requireDSN("partition", dsn, stderr) {
		return 1
	}
	db, err := openDB(dsn)
	if err != nil {
		fmt.Fprintf(stderr, "partition: %v\n", err)
		return 1
	}
	defer db.Close()

	res, err := partition.Maintain(context.Background(), db, time.Now().UTC())
	if err != nil {
		fmt.Fprintf(stderr, "partition: %v\n", err)
		return 1
	}
	if res.Skipped {
		fmt.Fprintln(stdout, "partition maintenance: skipped (another instance holds the lock)")
		return 0
	}
	for _, name := range res.Created {
		fmt.Fprintf(stdout, "partition maintenance: created %s\n", name)
	}
	for _, d := range res.Dropped {
		fmt.Fprintf(stdout, "partition maintenance: dropped %s [%s, %s)\n",
			d.Name, d.From.UTC().Format(time.RFC3339), d.To.UTC().Format(time.RFC3339))
	}
	for _, p := range res.Expiring {
		fmt.Fprintf(stdout, "partition maintenance: expiring soon %s at %s\n",
			p.Name, p.To.UTC().Format(time.RFC3339))
	}
	fmt.Fprintf(stdout, "partition maintenance: %d created, %d dropped, %d expiring soon\n",
		len(res.Created), len(res.Dropped), len(res.Expiring))
	return 0
}
