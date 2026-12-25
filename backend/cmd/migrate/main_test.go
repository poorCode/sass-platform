package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/migrations"
)

const seedPath = "../../../configs/models.yaml"

func TestRun_MigrateAndSeedCatalogAgainstTempDB(t *testing.T) {
	t.Parallel()
	db, dsn := dbtest.NewTempDB(t)

	var out, errOut bytes.Buffer
	code := run([]string{"migrate"}, dsn, &out, &errOut)
	if code != 0 {
		t.Fatalf("migrate exited %d: %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "migrated to version") {
		t.Errorf("migrate output = %q, want a 'migrated to version' line", out.String())
	}
	version, dirty, err := migrations.Version(dsn)
	if err != nil || version == 0 || dirty {
		t.Fatalf("after migrate: version=%d dirty=%v err=%v", version, dirty, err)
	}

	// Running migrate again is idempotent and exits 0.
	out.Reset()
	errOut.Reset()
	if code := run([]string{"migrate"}, dsn, &out, &errOut); code != 0 {
		t.Fatalf("second migrate exited %d: %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "up to date") {
		t.Errorf("second migrate output = %q, want 'up to date'", out.String())
	}

	// seed-catalog imports the repository seed file and writes ops_audit_events.
	out.Reset()
	errOut.Reset()
	code = run([]string{"seed-catalog", "-f", seedPath}, dsn, &out, &errOut)
	if code != 0 {
		t.Fatalf("seed-catalog exited %d: %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "models created") {
		t.Errorf("seed-catalog output = %q, want a summary line", out.String())
	}

	var models, prices, audits int
	if err := db.QueryRow(`SELECT count(*) FROM models`).Scan(&models); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT count(*) FROM model_prices`).Scan(&prices); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT count(*) FROM ops_audit_events WHERE actor = 'system'`).Scan(&audits); err != nil {
		t.Fatal(err)
	}
	if models == 0 || prices == 0 || audits == 0 {
		t.Fatalf("after seed-catalog: models=%d prices=%d audits=%d", models, prices, audits)
	}

	// Seeding a second time creates nothing.
	out.Reset()
	errOut.Reset()
	if code := run([]string{"seed-catalog", "-f", seedPath}, dsn, &out, &errOut); code != 0 {
		t.Fatalf("second seed-catalog exited %d: %s", code, errOut.String())
	}
	var modelsAfter int
	if err := db.QueryRow(`SELECT count(*) FROM models`).Scan(&modelsAfter); err != nil {
		t.Fatal(err)
	}
	if modelsAfter != models {
		t.Fatalf("second seed-catalog created %d more models", modelsAfter-models)
	}
}

func TestRun_PartitionMaintainsPartitions(t *testing.T) {
	t.Parallel()
	db, dsn := dbtest.TempDB(t)

	var out, errOut bytes.Buffer
	if code := run([]string{"partition"}, dsn, &out, &errOut); code != 0 {
		t.Fatalf("partition exited %d: %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "partition maintenance") {
		t.Errorf("partition output = %q, want a maintenance summary", out.String())
	}
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM pg_inherits WHERE inhparent = 'usage_events'::regclass`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n == 0 {
		t.Fatal("usage_events has no partitions after partition maintenance")
	}
}

func TestRun_UsageAndErrors(t *testing.T) {
	// Not parallel: subtests clear DATABASE_URL/TEST_DATABASE_URL via t.Setenv
	// so the "without DSN" cases behave the same under `make test-integration`
	// (which exports TEST_DATABASE_URL) as under a bare `go test`.
	_, dsn := dbtest.TempDB(t)

	cases := []struct {
		name     string
		args     []string
		dsn      string
		clearEnv bool
		wantCode int
		wantErr  string
	}{
		{name: "no args", args: nil, wantCode: 2, wantErr: "usage: migrate"},
		{name: "unknown subcommand", args: []string{"bogus"}, wantCode: 2, wantErr: "unknown subcommand"},
		{name: "migrate without DSN", args: []string{"migrate"}, clearEnv: true, wantCode: 1, wantErr: "DATABASE_URL"},
		{name: "seed-catalog without DSN", args: []string{"seed-catalog"}, clearEnv: true, wantCode: 1, wantErr: "DATABASE_URL"},
		{name: "partition without DSN", args: []string{"partition"}, clearEnv: true, wantCode: 1, wantErr: "DATABASE_URL"},
		{name: "seed-catalog missing file", args: []string{"seed-catalog", "-f", "/nonexistent/models.yaml"}, dsn: dsn, wantCode: 1, wantErr: "read catalog seed"},
		{name: "seed-catalog invalid flag", args: []string{"seed-catalog", "-bogus"}, dsn: dsn, wantCode: 2, wantErr: "flag provided but not defined"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.clearEnv {
				t.Setenv("DATABASE_URL", "")
				t.Setenv("TEST_DATABASE_URL", "")
			}
			var out, errOut bytes.Buffer
			code := run(tc.args, tc.dsn, &out, &errOut)
			if code != tc.wantCode {
				t.Fatalf("exit = %d, want %d (stderr: %s)", code, tc.wantCode, errOut.String())
			}
			if !strings.Contains(errOut.String(), tc.wantErr) {
				t.Fatalf("stderr = %q, want substring %q", errOut.String(), tc.wantErr)
			}
		})
	}
}

func TestExtractDSN_RemovesGlobalFlag(t *testing.T) {
	t.Parallel()
	cases := []struct {
		args     []string
		wantDSN  string
		wantRest []string
	}{
		{[]string{"migrate"}, "", []string{"migrate"}},
		{[]string{"migrate", "-dsn", "postgres://a"}, "postgres://a", []string{"migrate"}},
		{[]string{"seed-catalog", "--dsn=postgres://b", "-f", "x.yaml"}, "postgres://b", []string{"seed-catalog", "-f", "x.yaml"}},
		{[]string{"-dsn=postgres://c", "partition"}, "postgres://c", []string{"partition"}},
		{[]string{"migrate", "-dsn"}, "", []string{"migrate"}},
	}
	for _, tc := range cases {
		dsn, rest := extractDSN(tc.args)
		if dsn != tc.wantDSN {
			t.Errorf("extractDSN(%v) dsn = %q, want %q", tc.args, dsn, tc.wantDSN)
		}
		if strings.Join(rest, " ") != strings.Join(tc.wantRest, " ") {
			t.Errorf("extractDSN(%v) rest = %v, want %v", tc.args, rest, tc.wantRest)
		}
	}
}

func TestDatabaseURL_PrefersDATABASEURLThenTestDatabaseURL(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	t.Setenv("TEST_DATABASE_URL", "postgres://test")
	if got := databaseURL(); got != "postgres://test" {
		t.Fatalf("databaseURL() = %q, want postgres://test", got)
	}
	t.Setenv("DATABASE_URL", "postgres://prod")
	if got := databaseURL(); got != "postgres://prod" {
		t.Fatalf("databaseURL() = %q, want postgres://prod", got)
	}
	t.Setenv("DATABASE_URL", "")
	t.Setenv("TEST_DATABASE_URL", "")
	if got := databaseURL(); got != "" {
		t.Fatalf("databaseURL() = %q, want empty", got)
	}
}

func TestResolveSeedPath_PrefersWorkingDirectorySeed(t *testing.T) {
	// go test runs in cmd/migrate: neither candidate exists there, and the
	// fallback (used from backend/ by `make migrate`) is the backend-relative
	// path to the repository seed file.
	if got := resolveSeedPath(); got != seedPathFromBackend {
		t.Fatalf("resolveSeedPath() = %q, want %q", got, seedPathFromBackend)
	}
	if _, err := os.Stat(filepath.Join("..", "..", "..", "configs", "models.yaml")); err != nil {
		t.Fatalf("repository seed file missing: %v", err)
	}
}

func TestRun_UnreachableDatabaseFailsCleanly(t *testing.T) {
	t.Parallel()
	// 127.0.0.1:1 refuses connections; every subcommand that opens the DB
	// must report the failure and exit 1.
	dsn := "postgres://sass:sass@127.0.0.1:1/nope?sslmode=disable&connect_timeout=1"
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"migrate"}, "migrate: read version:"},
		{[]string{"seed-catalog", "-f", "../../../configs/models.yaml"}, "seed-catalog:"},
		{[]string{"partition"}, "partition:"},
	} {
		var out, errOut bytes.Buffer
		if code := run(tc.args, dsn, &out, &errOut); code != 1 {
			t.Errorf("%v exit = %d, want 1 (stderr: %s)", tc.args, code, errOut.String())
		}
		if !strings.Contains(errOut.String(), tc.want) {
			t.Errorf("%v stderr = %q, want substring %q", tc.args, errOut.String(), tc.want)
		}
	}
}
