package migrations_test

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/dbtest"
)

// asRole runs fn inside a transaction with the session role switched to role
// (SET LOCAL ROLE) so privilege assertions exercise the real grants.
func asRole(t *testing.T, db *sql.DB, role string, fn func(tx *sql.Tx) error) error {
	t.Helper()
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`SET LOCAL ROLE ` + role); err != nil {
		t.Fatalf("set role %s: %v", role, err)
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func TestAuditTables_AreMonthlyPartitionedAndMissingPartitionFailsWrite(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)

	for _, table := range []string{"audit_events", "ops_audit_events"} {
		var kind string
		if err := db.QueryRow(`SELECT relkind FROM pg_class WHERE relname = $1`, table).Scan(&kind); err != nil {
			t.Fatalf("look up %s: %v", table, err)
		}
		if kind != "p" {
			t.Fatalf("%s relkind = %q, want partitioned table 'p'", table, kind)
		}
		var strat string
		if err := db.QueryRow(`SELECT partstrat FROM pg_partitioned_table WHERE partrelid = $1::regclass`, table).Scan(&strat); err != nil {
			t.Fatalf("partition strategy of %s: %v", table, err)
		}
		if strat != "r" {
			t.Fatalf("%s partition strategy = %q, want range 'r'", table, strat)
		}

		// The current month has a monthly child partition named <table>_YYYY_MM.
		var child string
		query := `SELECT c.relname FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid
			WHERE i.inhparent = $1::regclass ORDER BY c.relname`
		if err := db.QueryRow(query, table).Scan(&child); err != nil {
			t.Fatalf("%s has no partition: %v", table, err)
		}
		if !strings.HasPrefix(child, table+"_") {
			t.Fatalf("%s partition name %q does not follow <table>_YYYY_MM", table, child)
		}
	}

	// A write outside every provisioned month fails (no automatic partition).
	_, err := db.Exec(`INSERT INTO audit_events (event_id, org_id, actor, action, target_type, target_id, created_at)
		VALUES ('aev_far', 'org_a', 'usr_1', 'login.succeeded', 'session', 'sess_1', '2099-03-01 00:00:00+00')`)
	assertPgError(t, err, "23514", "no partition")

	_, err = db.Exec(`INSERT INTO ops_audit_events (event_id, actor, action, target_type, target_id, created_at)
		VALUES ('oae_far', 'system', 'model.created', 'model', 'mdl_1', '2099-03-01 00:00:00+00')`)
	assertPgError(t, err, "23514", "no partition")
}

// T-AUD-06: audit tables deny UPDATE/DELETE/TRUNCATE to sass_app and carry the append-only trigger.
func TestAuditTables_AppendOnlyPrivilegesAndTrigger(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)

	// Seed one row as the owner so UPDATE/DELETE have something to target.
	mustExec(t, db, `INSERT INTO audit_events (event_id, org_id, actor, action, target_type, target_id)
		VALUES ('aev_1', 'org_a', 'usr_1', 'project.created', 'project', 'prj_1')`)
	mustExec(t, db, `INSERT INTO ops_audit_events (event_id, actor, action, target_type, target_id)
		VALUES ('oae_1', 'system', 'model.created', 'model', 'mdl_1')`)

	// The application role may INSERT and SELECT ...
	if err := asRole(t, db, "sass_app", func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO audit_events (event_id, org_id, actor, action, target_type, target_id)
			VALUES ('aev_app', 'org_a', 'usr_1', 'project.created', 'project', 'prj_2')`); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO ops_audit_events (event_id, actor, action, target_type, target_id)
			VALUES ('oae_app', 'system', 'model.created', 'model', 'mdl_2')`); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(`SELECT count(*) FROM audit_events`).Scan(&n); err != nil {
			return err
		}
		if n != 2 {
			return fmt.Errorf("sass_app sees %d audit_events, want 2", n)
		}
		if err := tx.QueryRow(`SELECT count(*) FROM ops_audit_events`).Scan(&n); err != nil {
			return err
		}
		if n != 2 {
			return fmt.Errorf("sass_app sees %d ops_audit_events, want 2", n)
		}
		return nil
	}); err != nil {
		t.Fatalf("sass_app insert/select: %v", err)
	}

	// ... but UPDATE, DELETE and TRUNCATE are denied by privilege.
	for _, stmt := range []struct {
		name string
		sql  string
	}{
		{"update audit_events", `UPDATE audit_events SET actor = 'usr_x' WHERE event_id = 'aev_1'`},
		{"delete audit_events", `DELETE FROM audit_events WHERE event_id = 'aev_1'`},
		{"truncate audit_events", `TRUNCATE audit_events`},
		{"update ops_audit_events", `UPDATE ops_audit_events SET actor = 'opu_x' WHERE event_id = 'oae_1'`},
		{"delete ops_audit_events", `DELETE FROM ops_audit_events WHERE event_id = 'oae_1'`},
		{"truncate ops_audit_events", `TRUNCATE ops_audit_events`},
	} {
		t.Run(stmt.name, func(t *testing.T) {
			err := asRole(t, db, "sass_app", func(tx *sql.Tx) error {
				_, err := tx.Exec(stmt.sql)
				return err
			})
			assertPgError(t, err, "42501", "permission denied")
		})
	}

	// The BEFORE UPDATE OR DELETE trigger raises even for the owner role
	// (defence in depth: privilege alone does not protect the owner).
	_, err := db.Exec(`UPDATE audit_events SET actor = 'usr_x' WHERE event_id = 'aev_1'`)
	assertPgError(t, err, "P0001", "append-only table")
	_, err = db.Exec(`DELETE FROM audit_events WHERE event_id = 'aev_1'`)
	assertPgError(t, err, "P0001", "append-only table")
	_, err = db.Exec(`UPDATE ops_audit_events SET actor = 'opu_x' WHERE event_id = 'oae_1'`)
	assertPgError(t, err, "P0001", "append-only table")
	_, err = db.Exec(`DELETE FROM ops_audit_events WHERE event_id = 'oae_1'`)
	assertPgError(t, err, "P0001", "append-only table")
}

// T-AUD-07: audit query indexes exist and support the query shapes.
func TestAuditTables_QueryIndexesExistAndAreUsed(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)

	required := map[string][]string{
		"audit_events": {
			"audit_events_org_created_idx",
			"audit_events_org_actor_created_idx",
			"audit_events_org_action_created_idx",
			"audit_events_org_target_created_idx",
			"audit_events_created_idx",
		},
		"ops_audit_events": {
			"ops_audit_events_created_idx",
			"ops_audit_events_target_created_idx",
			"ops_audit_events_actor_created_idx",
		},
	}
	for table, names := range required {
		for _, name := range names {
			var count int
			if err := db.QueryRow(`SELECT count(*) FROM pg_indexes WHERE tablename = $1 AND indexname = $2`, table, name).Scan(&count); err != nil {
				t.Fatal(err)
			}
			if count != 1 {
				t.Fatalf("index %s missing on %s", name, table)
			}
		}
	}

	// Seed rows across the two provisioned partitions, each partition with a
	// representative distribution, and ANALYZE so the planner has statistics.
	mustExec(t, db, `INSERT INTO audit_events (event_id, org_id, actor, action, target_type, target_id, created_at)
		SELECT 'aev_' || g,
		       'org_' || (g % 40),
		       'usr_' || (g % 25),
		       (ARRAY['project.created','api_key.created','member.role_changed','org.renamed'])[1 + (g % 4)],
		       (ARRAY['project','api_key','member','org'])[1 + (g % 4)],
		       'obj_' || (g % 60),
		       date_trunc('month', now()) + make_interval(months => g % 2) + ((g % 5000) || ' seconds')::interval
		FROM generate_series(1, 8000) g`)
	mustExec(t, db, `INSERT INTO ops_audit_events (event_id, actor, action, target_type, target_id, created_at)
		SELECT 'oae_' || g,
		       'opu_' || (g % 20),
		       (ARRAY['model.created','model.updated','model.status_changed','quota.updated'])[1 + (g % 4)],
		       (ARRAY['model','quota','org','user'])[1 + (g % 4)],
		       'obj_' || (g % 50),
		       date_trunc('month', now()) + make_interval(months => g % 2) + ((g % 5000) || ' seconds')::interval
		FROM generate_series(1, 8000) g`)
	mustExec(t, db, `ANALYZE audit_events`)
	mustExec(t, db, `ANALYZE ops_audit_events`)

	// Each query filters by the indexed columns and orders by created_at DESC
	// as the audit query endpoints do; the plan must include the index on
	// each partition (not a sequential scan).
	cases := []struct {
		name string
		// index columns signature that must appear in the plan's index names
		sig   string
		query string
	}{
		{
			name:  "audit_events (org_id, created_at DESC)",
			sig:   "_org_id_created_at_idx",
			query: `SELECT * FROM audit_events WHERE org_id = 'org_7' ORDER BY created_at DESC LIMIT 10`,
		},
		{
			name:  "audit_events (org_id, actor, created_at DESC)",
			sig:   "_org_id_actor_created_at_idx",
			query: `SELECT * FROM audit_events WHERE org_id = 'org_7' AND actor = 'usr_3' ORDER BY created_at DESC LIMIT 10`,
		},
		{
			name:  "audit_events (org_id, action, created_at DESC)",
			sig:   "_org_id_action_created_at_idx",
			query: `SELECT * FROM audit_events WHERE org_id = 'org_7' AND action = 'api_key.created' ORDER BY created_at DESC LIMIT 10`,
		},
		{
			name:  "audit_events (org_id, target_type, target_id, created_at DESC)",
			sig:   "_org_id_target_type_target_id_created_a", // child index names truncate at 63 bytes
			query: `SELECT * FROM audit_events WHERE org_id = 'org_7' AND target_type = 'api_key' AND target_id = 'obj_5' ORDER BY created_at DESC LIMIT 10`,
		},
		{
			name:  "ops_audit_events (created_at DESC)",
			sig:   "ops_audit_events_",
			query: `SELECT * FROM ops_audit_events ORDER BY created_at DESC LIMIT 10`,
		},
		{
			name:  "ops_audit_events (target_type, target_id, created_at DESC)",
			sig:   "_target_type_target_id_created_at_idx",
			query: `SELECT * FROM ops_audit_events WHERE target_type = 'model' AND target_id = 'obj_5' ORDER BY created_at DESC LIMIT 10`,
		},
		{
			name:  "ops_audit_events (actor, created_at DESC)",
			sig:   "_actor_created_at_idx",
			query: `SELECT * FROM ops_audit_events WHERE actor = 'opu_3' ORDER BY created_at DESC LIMIT 10`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rows, err := db.Query("EXPLAIN (COSTS OFF) " + tc.query)
			if err != nil {
				t.Fatalf("explain: %v", err)
			}
			defer rows.Close()
			var plan strings.Builder
			for rows.Next() {
				var line string
				if err := rows.Scan(&line); err != nil {
					t.Fatal(err)
				}
				plan.WriteString(line + "\n")
			}
			p := plan.String()
			if strings.Contains(p, "Seq Scan") {
				t.Fatalf("plan contains a sequential scan:\n%s", p)
			}
			if !strings.Contains(p, tc.sig) {
				t.Fatalf("plan does not use the expected index (missing %q):\n%s", tc.sig, p)
			}
		})
	}
}
