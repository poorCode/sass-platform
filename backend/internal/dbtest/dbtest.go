// Package dbtest centralises the connection addresses used by the integration
// test stack (backend/docker-compose.test.yml) and the helpers that open and
// migrate test databases. Tests read TEST_DATABASE_URL and TEST_REDIS_ADDR and
// fall back to the Compose defaults for local runs.
package dbtest

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/migrations"

	_ "github.com/jackc/pgx/v5/stdlib"
)

const (
	// DefaultDatabaseURL matches backend/docker-compose.test.yml.
	DefaultDatabaseURL = "postgres://sass:sass@127.0.0.1:15432/sass_platform_test_v1?sslmode=disable"
	// DefaultRedisAddr matches backend/docker-compose.test.yml.
	DefaultRedisAddr = "127.0.0.1:16379"
)

// DatabaseURL returns TEST_DATABASE_URL or the Compose default.
func DatabaseURL() string {
	if v := os.Getenv("TEST_DATABASE_URL"); v != "" {
		return v
	}
	return DefaultDatabaseURL
}

// RedisAddr returns TEST_REDIS_ADDR or the Compose default.
func RedisAddr() string {
	if v := os.Getenv("TEST_REDIS_ADDR"); v != "" {
		return v
	}
	return DefaultRedisAddr
}

const pingTimeout = 10 * time.Second

// Open opens a connection pool to url and closes it when the test finishes.
// It fails the test when the database is unreachable.
func Open(t testing.TB, url string) *sql.DB {
	t.Helper()
	db, err := sql.Open("pgx", url)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), pingTimeout)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		t.Fatalf("connect to test database (is the Compose stack up? run `make compose-up`): %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// Migrate applies the embedded migrations to url at most once per test
// process (ADR-0019: migration runs once per suite). The migration engine
// itself is idempotent, so concurrent test binaries sharing a database are
// safe: PostgreSQL advisory locks serialise them.
func Migrate(t testing.TB, url string) {
	t.Helper()
	migrateMu.Lock()
	err, ok := migrated[url]
	if !ok {
		err = migrations.Up(url)
		migrated[url] = err
	}
	migrateMu.Unlock()
	if err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
}

var (
	migrateMu sync.Mutex
	migrated  = map[string]error{}
)

// OpenMain opens TEST_DATABASE_URL and ensures the schema is migrated.
func OpenMain(t testing.TB) *sql.DB {
	t.Helper()
	url := DatabaseURL()
	Migrate(t, url)
	return Open(t, url)
}

// TempDB creates a throwaway database on the test PostgreSQL instance, runs
// all migrations against it and returns a pool connected to it plus its DSN.
// The database is dropped when the test finishes.
func TempDB(t testing.TB) (*sql.DB, string) {
	t.Helper()
	db, dsn := NewTempDB(t)
	Migrate(t, dsn)
	return db, dsn
}

// NewTempDB creates an empty throwaway database without migrating it. The
// database is dropped when the test finishes.
func NewTempDB(t testing.TB) (*sql.DB, string) {
	t.Helper()
	base := DatabaseURL()
	u, err := url.Parse(base)
	if err != nil {
		t.Fatalf("parse TEST_DATABASE_URL: %v", err)
	}

	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatalf("generate database name: %v", err)
	}
	name := "sass_tmp_" + hex.EncodeToString(suffix)

	adminURL := *u
	adminURL.Path = "/postgres"
	adminDSN := adminURL.String()

	admin, err := sql.Open("pgx", adminDSN)
	if err != nil {
		t.Fatalf("open admin database: %v", err)
	}
	defer admin.Close()

	ctx, cancel := context.WithTimeout(context.Background(), pingTimeout)
	defer cancel()
	// The name is generated from hex characters only, so direct interpolation
	// cannot inject SQL.
	if _, err := admin.ExecContext(ctx, fmt.Sprintf("CREATE DATABASE %s", name)); err != nil {
		t.Fatalf("create temp database: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		a, err := sql.Open("pgx", adminDSN)
		if err != nil {
			return
		}
		defer a.Close()
		_, _ = a.ExecContext(ctx, fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE)", name))
	})

	tempURL := *u
	tempURL.Path = "/" + name
	dsn := tempURL.String()
	db := Open(t, dsn)
	return db, dsn
}
