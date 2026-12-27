package migrations_test

import (
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
)

func mustExec(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.Exec(query, args...); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

func assertPgError(t *testing.T, err error, code string, contains string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected PostgreSQL error %s, got nil", code)
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Fatalf("expected *pgconn.PgError, got %T: %v", err, err)
	}
	if pgErr.Code != code {
		t.Fatalf("expected SQLSTATE %s, got %s (%v)", code, pgErr.Code, err)
	}
	if contains != "" && !strings.Contains(pgErr.Message, contains) {
		t.Fatalf("expected error message to contain %q, got %q", contains, pgErr.Message)
	}
}

// T-ISO-02: composite (org_id, project_id) FK rejects a mismatched org.
func TestProjectTables_CompositeForeignKeyRejectsWrongOrgID(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)

	mustExec(t, db, `INSERT INTO organizations (id, name) VALUES ('org_a', 'A'), ('org_b', 'B')`)
	mustExec(t, db, `INSERT INTO projects (id, org_id, name) VALUES ('prj_a', 'org_a', 'default')`)

	// api_keys: org_id must match the project's org.
	_, err := db.Exec(`INSERT INTO api_keys (key_id, org_id, project_id, name, key_hash, last4, created_by)
		VALUES ('key_1', 'org_b', 'prj_a', 'k', 'hash1', 'abcd', 'usr_x')`)
	assertPgError(t, err, "23503", "")

	// quotas: same composite FK.
	_, err = db.Exec(`INSERT INTO quotas (org_id, project_id, rpm, tpm, concurrency, monthly_token_quota)
		VALUES ('org_b', 'prj_a', 600, 200000, 50, 10000000)`)
	assertPgError(t, err, "23503", "")

	// Correct org_id is accepted.
	mustExec(t, db, `INSERT INTO api_keys (key_id, org_id, project_id, name, key_hash, last4, created_by)
		VALUES ('key_2', 'org_a', 'prj_a', 'k', 'hash2', 'wxyz', 'usr_x')`)
	mustExec(t, db, `INSERT INTO quotas (org_id, project_id, rpm, tpm, concurrency, monthly_token_quota)
		VALUES ('org_a', 'prj_a', 600, 200000, 50, 10000000)`)

	// personal_api_keys: composite (org_id, project_id) FK rejects a mismatched org.
	mustExec(t, db, `INSERT INTO users (user_id, email, password_hash) VALUES ('usr_a', 'a@example.com', 'x')`)
	mustExec(t, db, `INSERT INTO memberships (mem_id, user_id, org_id, role) VALUES ('mem_a', 'usr_a', 'org_a', 'owner')`)
	_, err = db.Exec(`INSERT INTO personal_api_keys (key_id, org_id, user_id, project_id, key_hash, last4)
		VALUES ('pky_1', 'org_b', 'usr_a', 'prj_a', 'phash1', 'abcd')`)
	assertPgError(t, err, "23503", "")
	mustExec(t, db, `INSERT INTO personal_api_keys (key_id, org_id, user_id, project_id, key_hash, last4)
		VALUES ('pky_2', 'org_a', 'usr_a', 'prj_a', 'phash2', 'abcd')`)
}
