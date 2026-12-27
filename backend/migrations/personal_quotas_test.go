package migrations_test

import (
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/dbtest"
)

// Personal Quota schema constraints (ADR-0023): one row per (org_id, user_id),
// monthly_pt_micro is a non-negative bigint (explicit 0 is valid), and the
// composite FK targets the Organization Membership (cross-org user ids are
// rejected). Removing a membership cascades to its quota row.
func TestPersonalQuotas_Constraints(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)

	mustExec(t, db, `INSERT INTO organizations (id, name) VALUES ('org_a', 'A'), ('org_b', 'B')`)
	mustExec(t, db, `INSERT INTO users (user_id, email, password_hash) VALUES ('usr_a', 'a@example.com', 'x'), ('usr_b', 'b@example.com', 'x')`)
	mustExec(t, db, `INSERT INTO memberships (mem_id, user_id, org_id, role) VALUES
		('mem_a', 'usr_a', 'org_a', 'developer'), ('mem_b', 'usr_b', 'org_a', 'viewer')`)

	// A quota row is accepted; explicit 0 (禁止调用) is valid and updated_at defaults.
	mustExec(t, db, `INSERT INTO personal_quotas (org_id, user_id, monthly_pt_micro, updated_by)
		VALUES ('org_a', 'usr_a', 0, 'usr_admin')`)
	var monthly int64
	var updatedAt time.Time
	if err := db.QueryRow(`SELECT monthly_pt_micro, updated_at FROM personal_quotas WHERE org_id = 'org_a' AND user_id = 'usr_a'`).
		Scan(&monthly, &updatedAt); err != nil || monthly != 0 || updatedAt.IsZero() {
		t.Fatalf("stored row = monthly %d updated_at %v (%v)", monthly, updatedAt, err)
	}

	// Primary key (org_id, user_id): a duplicate row is rejected.
	_, err := db.Exec(`INSERT INTO personal_quotas (org_id, user_id, monthly_pt_micro, updated_by)
		VALUES ('org_a', 'usr_a', 200000000, 'usr_admin')`)
	assertPgError(t, err, "23505", "")

	// Negative quota is rejected by the CHECK constraint.
	_, err = db.Exec(`INSERT INTO personal_quotas (org_id, user_id, monthly_pt_micro, updated_by)
		VALUES ('org_a', 'usr_b', -1, 'usr_admin')`)
	assertPgError(t, err, "23514", "")

	// updated_by is required.
	_, err = db.Exec(`INSERT INTO personal_quotas (org_id, user_id, monthly_pt_micro)
		VALUES ('org_a', 'usr_b', 100)`)
	assertPgError(t, err, "23502", "")

	// Composite FK to memberships (org_id, user_id): the user has no membership
	// in org_b, so the row is rejected even though the user exists.
	_, err = db.Exec(`INSERT INTO personal_quotas (org_id, user_id, monthly_pt_micro, updated_by)
		VALUES ('org_b', 'usr_a', 100, 'usr_admin')`)
	assertPgError(t, err, "23503", "")

	// Deleting the membership cascades to its quota row.
	mustExec(t, db, `INSERT INTO personal_quotas (org_id, user_id, monthly_pt_micro, updated_by)
		VALUES ('org_a', 'usr_b', 100, 'usr_admin')`)
	mustExec(t, db, `DELETE FROM memberships WHERE mem_id = 'mem_b'`)
	var remaining int
	if err := db.QueryRow(`SELECT count(*) FROM personal_quotas WHERE org_id = 'org_a' AND user_id = 'usr_b'`).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("quota rows after membership delete = %d (%v), want 0", remaining, err)
	}
}
