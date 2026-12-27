package migrations_test

import (
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/dbtest"
)

// Quota Request schema constraints (ADR-0023, GLOSSARY.md Quota Request):
// requested_pt_micro > 0, reason 1..500 chars, status in pending/approved/
// rejected/cancelled (default pending), at most one pending request per
// (org_id, user_id) enforced by a partial unique index, and a composite FK to
// memberships (org_id, user_id) with ON DELETE CASCADE.
func TestQuotaRequests_Constraints(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)

	mustExec(t, db, `INSERT INTO organizations (id, name) VALUES ('org_a', 'A'), ('org_b', 'B')`)
	mustExec(t, db, `INSERT INTO users (user_id, email, password_hash) VALUES ('usr_a', 'a@example.com', 'x'), ('usr_b', 'b@example.com', 'x')`)
	mustExec(t, db, `INSERT INTO memberships (mem_id, user_id, org_id, role) VALUES
		('mem_a', 'usr_a', 'org_a', 'developer'), ('mem_b', 'usr_b', 'org_a', 'viewer')`)

	// A request is accepted with defaults: status pending, timestamps set,
	// decision fields NULL; a 500-char reason is the inclusive upper bound.
	mustExec(t, db, `INSERT INTO quota_requests (request_id, org_id, user_id, requested_pt_micro, reason)
		VALUES ('qtr_a1', 'org_a', 'usr_a', 300000000, 'need more budget')`)
	var status string
	var createdAt, updatedAt time.Time
	var decidedBy, decisionNote *string
	var decidedAt *time.Time
	if err := db.QueryRow(`SELECT status, created_at, updated_at, decided_by, decision_note, decided_at
		FROM quota_requests WHERE request_id = 'qtr_a1'`).
		Scan(&status, &createdAt, &updatedAt, &decidedBy, &decisionNote, &decidedAt); err != nil {
		t.Fatal(err)
	}
	if status != "pending" || createdAt.IsZero() || updatedAt.IsZero() || decidedBy != nil || decisionNote != nil || decidedAt != nil {
		t.Fatalf("defaults = status %q created %v updated %v decided %v/%v/%v", status, createdAt, updatedAt, decidedBy, decisionNote, decidedAt)
	}
	mustExec(t, db, `INSERT INTO quota_requests (request_id, org_id, user_id, requested_pt_micro, reason)
		VALUES ('qtr_a2', 'org_a', 'usr_b', 1, $1)`, strings.Repeat("理", 500))

	// requested_pt_micro must be > 0.
	_, err := db.Exec(`INSERT INTO quota_requests (request_id, org_id, user_id, requested_pt_micro, reason)
		VALUES ('qtr_zero', 'org_a', 'usr_b', 0, 'zero')`)
	assertPgError(t, err, "23514", "")
	_, err = db.Exec(`INSERT INTO quota_requests (request_id, org_id, user_id, requested_pt_micro, reason)
		VALUES ('qtr_neg', 'org_a', 'usr_b', -1, 'negative')`)
	assertPgError(t, err, "23514", "")

	// reason must be 1..500 characters.
	_, err = db.Exec(`INSERT INTO quota_requests (request_id, org_id, user_id, requested_pt_micro, reason)
		VALUES ('qtr_empty', 'org_a', 'usr_b', 100, '')`)
	assertPgError(t, err, "23514", "")
	_, err = db.Exec(`INSERT INTO quota_requests (request_id, org_id, user_id, requested_pt_micro, reason)
		VALUES ('qtr_long', 'org_a', 'usr_b', 100, $1)`, strings.Repeat("x", 501))
	assertPgError(t, err, "23514", "")

	// status must be one of pending/approved/rejected/cancelled.
	_, err = db.Exec(`INSERT INTO quota_requests (request_id, org_id, user_id, requested_pt_micro, reason, status)
		VALUES ('qtr_badstatus', 'org_b', 'usr_a', 100, 'x', 'open')`)
	assertPgError(t, err, "23514", "")
	// decision_note is either NULL or 1..500 characters.
	_, err = db.Exec(`INSERT INTO quota_requests (request_id, org_id, user_id, requested_pt_micro, reason, decision_note)
		VALUES ('qtr_longnote', 'org_b', 'usr_a', 100, 'x', $1)`, strings.Repeat("n", 501))
	assertPgError(t, err, "23514", "")

	// Partial unique index: a second pending request for the same
	// (org_id, user_id) is rejected (23505), also for a different org row.
	_, err = db.Exec(`INSERT INTO quota_requests (request_id, org_id, user_id, requested_pt_micro, reason)
		VALUES ('qtr_a3', 'org_a', 'usr_a', 100, 'another pending')`)
	assertPgError(t, err, "23505", "")

	// Once the pending request is no longer pending, a new pending one is
	// allowed; non-pending rows are not limited.
	mustExec(t, db, `UPDATE quota_requests SET status = 'approved', decided_by = 'usr_admin', decided_at = now() WHERE request_id = 'qtr_a1'`)
	mustExec(t, db, `INSERT INTO quota_requests (request_id, org_id, user_id, requested_pt_micro, reason)
		VALUES ('qtr_a4', 'org_a', 'usr_a', 100, 'new pending')`)
	mustExec(t, db, `UPDATE quota_requests SET status = 'rejected', decision_note = 'no' WHERE request_id = 'qtr_a4'`)
	mustExec(t, db, `INSERT INTO quota_requests (request_id, org_id, user_id, requested_pt_micro, reason, status)
		VALUES ('qtr_a5', 'org_a', 'usr_a', 100, 'cancelled one', 'cancelled')`)
	// Another org's pending row for the same user id is a distinct membership
	// scope (here blocked only by the FK because usr_a is not a member of org_b).
	_, err = db.Exec(`INSERT INTO quota_requests (request_id, org_id, user_id, requested_pt_micro, reason)
		VALUES ('qtr_cross', 'org_b', 'usr_a', 100, 'cross org')`)
	assertPgError(t, err, "23503", "")

	// Composite FK (org_id, user_id) -> memberships: usr_b has no membership
	// in org_b.
	_, err = db.Exec(`INSERT INTO quota_requests (request_id, org_id, user_id, requested_pt_micro, reason)
		VALUES ('qtr_b1', 'org_b', 'usr_b', 100, 'no membership')`)
	assertPgError(t, err, "23503", "")

	// Deleting a membership cascades to its quota requests.
	mustExec(t, db, `DELETE FROM memberships WHERE mem_id = 'mem_b'`)
	var remaining int
	if err := db.QueryRow(`SELECT count(*) FROM quota_requests WHERE org_id = 'org_a' AND user_id = 'usr_b'`).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("quota_requests after membership delete = %d (%v), want 0", remaining, err)
	}
}

// The lookup indexes exist: (org_id, status, created_at DESC) for the
// Owner/Admin list and (org_id, user_id, created_at DESC) for a member's own
// history.
func TestQuotaRequests_Indexes(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	rows, err := db.Query(`SELECT indexname FROM pg_indexes WHERE schemaname = 'public' AND tablename = 'quota_requests'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		got[name] = true
	}
	for _, want := range []string{
		"quota_requests_pkey",
		"quota_requests_one_pending_idx",
		"quota_requests_org_status_created_idx",
		"quota_requests_org_user_created_idx",
	} {
		if !got[want] {
			t.Errorf("missing index %q (have: %v)", want, got)
		}
	}
}
