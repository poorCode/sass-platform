package migrations_test

import (
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/dbtest"
)

// IMP-08: usage_exports carries org_id (T-ISO-06), checks status/granularity
// and half-open range, and the app role can read/write it.
func TestUsageExportsTable_TenantScopedAndConstrained(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	mustExec(t, db, `INSERT INTO organizations (id, name) VALUES ('org_a', 'A')`)
	now := time.Now().UTC()
	mustExec(t, db, `INSERT INTO usage_exports (id, org_id, created_by, granularity, from_ts, to_ts, expires_at)
		VALUES ('exp_1', 'org_a', 'usr_1', 'day', $1, $2, $3)`, now.Add(-24*time.Hour), now, now.Add(24*time.Hour))

	// Invalid status / granularity / range are rejected.
	_, err := db.Exec(`INSERT INTO usage_exports (id, org_id, created_by, status, granularity, from_ts, to_ts, expires_at)
		VALUES ('exp_bad_status', 'org_a', 'usr_1', 'weird', 'day', $1, $2, $3)`, now.Add(-time.Hour), now, now.Add(time.Hour))
	assertPgError(t, err, "23514", "")
	_, err = db.Exec(`INSERT INTO usage_exports (id, org_id, created_by, granularity, from_ts, to_ts, expires_at)
		VALUES ('exp_bad_gran', 'org_a', 'usr_1', 'minute', $1, $2, $3)`, now.Add(-time.Hour), now, now.Add(time.Hour))
	assertPgError(t, err, "23514", "")
	_, err = db.Exec(`INSERT INTO usage_exports (id, org_id, created_by, granularity, from_ts, to_ts, expires_at)
		VALUES ('exp_bad_range', 'org_a', 'usr_1', 'day', $1, $2, $3)`, now, now.Add(-time.Hour), now.Add(time.Hour))
	assertPgError(t, err, "23514", "")
	// org_id is required and must reference an organization.
	_, err = db.Exec(`INSERT INTO usage_exports (id, org_id, created_by, granularity, from_ts, to_ts, expires_at)
		VALUES ('exp_bad_org', 'org_missing', 'usr_1', 'day', $1, $2, $3)`, now.Add(-time.Hour), now, now.Add(time.Hour))
	assertPgError(t, err, "23503", "")

	// App role can use the table.
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`SET LOCAL ROLE sass_app`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`INSERT INTO usage_exports (id, org_id, created_by, granularity, from_ts, to_ts, expires_at)
		VALUES ('exp_app', 'org_a', 'usr_1', 'hour', $1, $2, $3)`, now.Add(-time.Hour), now, now.Add(time.Hour)); err != nil {
		t.Fatalf("sass_app insert: %v", err)
	}
	var n int
	if err := tx.QueryRow(`SELECT count(*) FROM usage_exports WHERE org_id = 'org_a'`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("sass_app select count = %d err=%v", n, err)
	}
}
