// Package dbtest centralises the connection addresses used by the integration
// test stack (backend/docker-compose.test.yml) and the helpers that open and
// migrate test databases. Tests read TEST_DATABASE_URL and TEST_REDIS_ADDR and
// fall back to the Compose defaults for local runs.
//
// The stack is shared by every test binary (and by parallel agents): test
// Redis clients must be built with RedisConf/Redis/RedisAt (never a bare
// redis.MustNewRedis, whose default 1s connect ping fails under load) and
// every test namespaces its keys so no test ever needs FLUSHDB.
package dbtest

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/migrations"
	"github.com/zeromicro/go-zero/core/stores/redis"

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

// RedisConf is the go-zero Redis configuration for the shared test Redis.
// NonBlock skips go-zero's connect-time PING, whose 1s default timeout flakes
// when many test binaries connect at once; each command still has its own
// timeout and the first real command surfaces a dead Redis as an error.
func RedisConf() redis.RedisConf {
	return redis.RedisConf{Host: RedisAddr(), Type: "node", NonBlock: true, PingTimeout: 5 * time.Second}
}

// Redis returns a client for the shared test Redis. Use this (or RedisAt)
// instead of redis.MustNewRedis in tests.
func Redis(t testing.TB) *redis.Redis {
	t.Helper()
	return RedisAt(t, RedisAddr())
}

// RedisAt returns a client for the Redis at addr (e.g. a closed port to
// exercise dependency-failure paths).
func RedisAt(t testing.TB, addr string) *redis.Redis {
	t.Helper()
	rds, err := redis.NewRedis(redis.RedisConf{Host: addr, Type: "node", NonBlock: true, PingTimeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("create redis client for %s: %v", addr, err)
	}
	return rds
}

const pingTimeout = 10 * time.Second

// maxOpenConns caps each test database pool: dozens of parallel test binaries
// share one Postgres instance, and an unbounded default pool (unlimited open
// connections per database, one database per TempDB call) exhausts
// max_connections.
const maxOpenConns = 8

// staleTempDBAge is how old a sass_tmp_* database must be before a later test
// process may drop it (a leftover from a crashed/killed test run; live runs
// drop their own databases in t.Cleanup).
const staleTempDBAge = 30 * time.Minute

// Open opens a connection pool to url and closes it when the test finishes.
// It fails the test when the database is unreachable.
func Open(t testing.TB, url string) *sql.DB {
	t.Helper()
	db, err := sql.Open("pgx", url)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	db.SetMaxOpenConns(maxOpenConns)
	db.SetMaxIdleConns(maxOpenConns)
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
// process per url. The migration engine itself is idempotent, so concurrent
// test binaries sharing a database are safe: PostgreSQL advisory locks
// serialise them.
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
// database is dropped when the test finishes. The name embeds the creation
// time so a later test process can drop databases left behind by crashed or
// killed runs (see dropStaleTempDBs).
func NewTempDB(t testing.TB) (*sql.DB, string) {
	t.Helper()
	base := DatabaseURL()
	u, err := url.Parse(base)
	if err != nil {
		t.Fatalf("parse TEST_DATABASE_URL: %v", err)
	}

	suffix := make([]byte, 6)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatalf("generate database name: %v", err)
	}
	// sass_tmp_<unix millis base36>_<12 hex chars>.
	name := fmt.Sprintf("sass_tmp_%s_%s", strconv.FormatInt(time.Now().UnixMilli(), 36), hex.EncodeToString(suffix))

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
	dropStaleTempDBs(ctx, admin, adminDSN)
	// The name is generated from base36/hex characters only, so direct
	// interpolation cannot inject SQL.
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

var (
	staleCleanMu   sync.Mutex
	staleCleanDone bool
)

// dropStaleTempDBs drops sass_tmp_* databases older than staleTempDBAge left
// behind by crashed test runs (t.Cleanup does not run when a test binary is
// killed; the Compose Postgres tmpfs filled up with them before). Runs at most
// once per test process; failures are ignored (best effort).
func dropStaleTempDBs(ctx context.Context, admin *sql.DB, adminDSN string) {
	staleCleanMu.Lock()
	defer staleCleanMu.Unlock()
	if staleCleanDone {
		return
	}
	staleCleanDone = true

	rows, err := admin.QueryContext(ctx, `SELECT datname FROM pg_database WHERE datname LIKE 'sass_tmp_%'`)
	if err != nil {
		return
	}
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err == nil {
			names = append(names, n)
		}
	}
	_ = rows.Close()

	cutoff := time.Now().Add(-staleTempDBAge)
	for _, n := range names {
		// Name format: sass_tmp_<unix millis base36>_<hex>. Unknown formats
		// (old runs without the timestamp) are left alone.
		parts := strings.Split(n, "_")
		if len(parts) != 4 || parts[0] != "sass" || parts[1] != "tmp" {
			continue
		}
		ms, err := strconv.ParseInt(parts[2], 36, 64)
		if err != nil {
			continue
		}
		if time.UnixMilli(ms).After(cutoff) {
			continue
		}
		_, _ = admin.ExecContext(ctx, fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE)", n))
	}
}

// RedisFromConf returns a client built from a go-zero RedisConf (e.g. a
// server test's config.Config Redis override). The connect-time ping is
// always skipped and PingTimeout defaulted to 5s so tests against a closed
// port or a busy shared Redis do not fail at client construction.
func RedisFromConf(t testing.TB, conf redis.RedisConf) *redis.Redis {
	t.Helper()
	conf.NonBlock = true
	if conf.PingTimeout <= 0 {
		conf.PingTimeout = 5 * time.Second
	}
	rds, err := redis.NewRedis(conf)
	if err != nil {
		t.Fatalf("create redis client for %s: %v", conf.Host, err)
	}
	return rds
}
