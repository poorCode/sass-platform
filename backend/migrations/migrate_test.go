package migrations_test

import (
	"sync"
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/migrations"
)

func TestUp_AppliesMigrationsAndIsIdempotent(t *testing.T) {
	t.Parallel()
	_, dsn := dbtest.NewTempDB(t)

	if err := migrations.Up(dsn); err != nil {
		t.Fatalf("first Up: %v", err)
	}
	v1, dirty, err := migrations.Version(dsn)
	if err != nil {
		t.Fatalf("Version after first Up: %v", err)
	}
	if v1 == 0 {
		t.Fatal("expected a non-zero migration version after Up")
	}
	if dirty {
		t.Fatal("expected clean schema_migrations after Up")
	}

	// Re-running against an already migrated database must be a no-op.
	if err := migrations.Up(dsn); err != nil {
		t.Fatalf("second Up: %v", err)
	}
	v2, dirty, err := migrations.Version(dsn)
	if err != nil {
		t.Fatalf("Version after second Up: %v", err)
	}
	if v2 != v1 || dirty {
		t.Fatalf("second Up changed version: got (%d, dirty=%v), want (%d, dirty=false)", v2, dirty, v1)
	}
}

func TestUp_ConcurrentCallersSerialiseOnAdvisoryLock(t *testing.T) {
	t.Parallel()
	_, dsn := dbtest.NewTempDB(t)

	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = migrations.Up(dsn)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent Up #%d: %v", i, err)
		}
	}
}

func TestVersion_OnEmptyDatabaseReportsZero(t *testing.T) {
	t.Parallel()
	_, dsn := dbtest.NewTempDB(t)

	v, dirty, err := migrations.Version(dsn)
	if err != nil {
		t.Fatalf("Version on empty database: %v", err)
	}
	if v != 0 || dirty {
		t.Fatalf("Version on empty database = (%d, dirty=%v), want (0, false)", v, dirty)
	}
}

func TestUp_UnreachableDatabaseReturnsError(t *testing.T) {
	t.Parallel()
	// 127.0.0.1:1 refuses connections quickly.
	err := migrations.Up("postgres://sass:sass@127.0.0.1:1/nope?sslmode=disable&connect_timeout=1")
	if err == nil {
		t.Fatal("Up against an unreachable database returned nil")
	}
}
