package migrations_test

import (
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/dbtest"
)

// Personal API Key schema constraints (ADR-0023, docs/architecture/data-plane-gateway.md):
// at most one non-revoked personal key per membership, terminal revoked status,
// SHA-256 hash uniqueness, last4 length and the membership composite FK.
func TestPersonalAPIKeys_Constraints(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)

	mustExec(t, db, `INSERT INTO organizations (id, name) VALUES ('org_a', 'A')`)
	mustExec(t, db, `INSERT INTO projects (id, org_id, name) VALUES ('prj_a', 'org_a', 'default')`)
	mustExec(t, db, `INSERT INTO users (user_id, email, password_hash) VALUES ('usr_a', 'a@example.com', 'x'), ('usr_b', 'b@example.com', 'x')`)
	mustExec(t, db, `INSERT INTO memberships (mem_id, user_id, org_id, role) VALUES
		('mem_a', 'usr_a', 'org_a', 'viewer'), ('mem_b', 'usr_b', 'org_a', 'developer')`)

	// A non-revoked key is accepted and defaults to status='active'.
	mustExec(t, db, `INSERT INTO personal_api_keys (key_id, org_id, user_id, project_id, key_hash, last4)
		VALUES ('pky_1', 'org_a', 'usr_a', 'prj_a', 'hash1', 'abcd')`)
	var status string
	if err := db.QueryRow(`SELECT status FROM personal_api_keys WHERE key_id = 'pky_1'`).Scan(&status); err != nil || status != "active" {
		t.Fatalf("default status = %q (%v), want active", status, err)
	}

	// Second non-revoked key for the same membership is rejected (partial unique index).
	_, err := db.Exec(`INSERT INTO personal_api_keys (key_id, org_id, user_id, project_id, key_hash, last4)
		VALUES ('pky_2', 'org_a', 'usr_a', 'prj_a', 'hash2', 'wxyz')`)
	assertPgError(t, err, "23505", "")

	// Once the first is revoked a replacement key is accepted.
	mustExec(t, db, `UPDATE personal_api_keys SET status = 'revoked', revoked_at = now() WHERE key_id = 'pky_1'`)
	mustExec(t, db, `INSERT INTO personal_api_keys (key_id, org_id, user_id, project_id, key_hash, last4)
		VALUES ('pky_2', 'org_a', 'usr_a', 'prj_a', 'hash2', 'wxyz')`)

	// key_hash is globally unique; the same hash cannot back two keys.
	_, err = db.Exec(`INSERT INTO personal_api_keys (key_id, org_id, user_id, project_id, key_hash, last4)
		VALUES ('pky_3', 'org_a', 'usr_b', 'prj_a', 'hash2', 'efgh')`)
	assertPgError(t, err, "23505", "")

	// last4 must be exactly 4 chars; status is constrained to active/revoked.
	_, err = db.Exec(`INSERT INTO personal_api_keys (key_id, org_id, user_id, project_id, key_hash, last4)
		VALUES ('pky_4', 'org_a', 'usr_b', 'prj_a', 'hash4', 'abc')`)
	assertPgError(t, err, "23514", "")
	_, err = db.Exec(`INSERT INTO personal_api_keys (key_id, org_id, user_id, project_id, key_hash, last4, status)
		VALUES ('pky_5', 'org_a', 'usr_b', 'prj_a', 'hash5', 'abcd', 'disabled')`)
	assertPgError(t, err, "23514", "")

	// Membership composite FK: a user without a membership in the org is rejected.
	_, err = db.Exec(`INSERT INTO personal_api_keys (key_id, org_id, user_id, project_id, key_hash, last4)
		VALUES ('pky_6', 'org_a', 'usr_none', 'prj_a', 'hash6', 'abcd')`)
	assertPgError(t, err, "23503", "")
}
