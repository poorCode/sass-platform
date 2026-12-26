// Package migrations embeds and applies the PostgreSQL schema migrations.
//
// Migrations are numbered SQL files in this directory following the
// golang-migrate naming convention (up-only: every migration must stay
// forward compatible — add columns/tables first, drop old ones in a later
// release). The schema itself is exercised by the tests in this package.
package migrations

import (
	"database/sql"
	"embed"
	"errors"
	"fmt"

	"github.com/golang-migrate/migrate/v4"
	pgxmigrate "github.com/golang-migrate/migrate/v4/database/pgx/v5"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" database/sql driver
)

//go:embed *.sql
var files embed.FS

// Up applies all pending migrations to databaseURL. Running it against an
// up-to-date database is a no-op. Concurrent callers are serialised by
// golang-migrate's PostgreSQL advisory lock.
func Up(databaseURL string) error {
	return run(databaseURL, func(m *migrate.Migrate) error {
		if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
			return err
		}
		return nil
	})
}

// Version returns the current migration version and dirty flag. A database
// without any applied migration reports version 0 and dirty=false.
func Version(databaseURL string) (version uint, dirty bool, err error) {
	err = run(databaseURL, func(m *migrate.Migrate) error {
		v, d, verr := m.Version()
		if errors.Is(verr, migrate.ErrNilVersion) {
			version, dirty = 0, false
			return nil
		}
		version, dirty = v, d
		return verr
	})
	return version, dirty, err
}

func run(databaseURL string, fn func(*migrate.Migrate) error) error {
	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer func() {
		_ = db.Close()
	}()

	if err := db.Ping(); err != nil {
		return fmt.Errorf("connect to database: %w", err)
	}

	driver, err := pgxmigrate.WithInstance(db, &pgxmigrate.Config{})
	if err != nil {
		return fmt.Errorf("create migration driver: %w", err)
	}

	src, err := iofs.New(files, ".")
	if err != nil {
		return fmt.Errorf("load migration files: %w", err)
	}

	m, err := migrate.NewWithInstance("iofs", src, "pgx5", driver)
	if err != nil {
		return fmt.Errorf("create migrator: %w", err)
	}

	runErr := fn(m)
	_, dbCloseErr := m.Close()
	if runErr != nil {
		return runErr
	}
	if dbCloseErr != nil {
		return fmt.Errorf("close migration driver: %w", dbCloseErr)
	}
	return nil
}
