package migrations_test

import (
	"slices"
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/dbtest"
)

// TestSchema_AllTablesExist locks the IMP-02 table inventory: every table named
// in docs/implementation-plan.md IMP-02 must exist after migration.
func TestSchema_AllTablesExist(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)

	want := []string{
		"organizations", "users", "memberships", "invitations", "sessions", "user_identities",
		"projects", "api_keys", "quotas", "personal_api_keys", "personal_quotas",
		"quota_requests",
		"models", "model_prices",
		"usage_events", "call_records", "usage_aggregates", "usage_costs",
		"audit_events", "ops_audit_events",
		"ops_users", "ops_sessions", "password_reset_tokens",
		"usage_exports",
	}
	rows, err := db.Query(`SELECT tablename FROM pg_tables WHERE schemaname = 'public'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		got = append(got, name)
	}
	for _, w := range want {
		if !slices.Contains(got, w) {
			t.Errorf("missing table %q (have: %v)", w, got)
		}
	}
}

// TestSchema_TenantTablesCarryOrgID is the T-ISO-06 migration checklist:
// every tenant-scoped table carries org_id, every project-level table carries
// project_id with a composite FK to projects(org_id, id), and platform-level
// tables (models, model_prices, ops_*, user_identities) do not carry org_id.
func TestSchema_TenantTablesCarryOrgID(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)

	columns := func(table string) map[string]bool {
		t.Helper()
		rows, err := db.Query(`SELECT column_name FROM information_schema.columns
			WHERE table_schema = 'public' AND table_name = $1`, table)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		out := map[string]bool{}
		for rows.Next() {
			var c string
			if err := rows.Scan(&c); err != nil {
				t.Fatal(err)
			}
			out[c] = true
		}
		return out
	}

	// Tenant-scoped, org-level: org_id must exist.
	for _, table := range []string{
		"memberships", "invitations", "projects", "quotas",
		"api_keys", "personal_quotas", "quota_requests", "audit_events", "ops_audit_events", "usage_exports",
	} {
		if !columns(table)["org_id"] {
			t.Errorf("tenant table %s is missing org_id", table)
		}
	}

	// Project-level tables: org_id + project_id with a composite FK
	// (org_id, project_id) -> projects(org_id, id) (ADR-0001).
	projectLevel := []string{"api_keys", "quotas", "personal_api_keys"}
	for _, table := range projectLevel {
		cols := columns(table)
		if !cols["org_id"] || !cols["project_id"] {
			t.Errorf("project-level table %s must carry org_id and project_id", table)
			continue
		}
		var count int
		err := db.QueryRow(`SELECT count(*) FROM pg_constraint c
			WHERE c.conrelid = $1::regclass AND c.contype = 'f'
			  AND c.confrelid = 'projects'::regclass
			  AND array_length(c.conkey, 1) = 2
			  AND (SELECT array_agg(attname::text ORDER BY attname::text) FROM pg_attribute
			       WHERE attrelid = c.conrelid AND attnum = ANY(c.conkey)) = ARRAY['org_id', 'project_id']`,
			table).Scan(&count)
		if err != nil {
			t.Fatal(err)
		}
		if count == 0 {
			t.Errorf("%s lacks composite FK (org_id, project_id) -> projects(org_id, id)", table)
		}
	}

	// Metering fact tables carry org_id/project_id as plain columns (no FKs,
	// ADR-0002).
	for _, table := range []string{"usage_events", "call_records", "usage_aggregates", "usage_costs"} {
		cols := columns(table)
		if !cols["org_id"] || !cols["project_id"] {
			t.Errorf("metering table %s must carry org_id and project_id", table)
		}
	}

	// Platform-level tables are global and carry no org_id.
	for _, table := range []string{"models", "model_prices", "ops_users", "ops_sessions", "user_identities"} {
		if columns(table)["org_id"] {
			t.Errorf("platform-level table %s must not carry org_id", table)
		}
	}

	// Soft-delete column deleted_at where lifecycle requires it.
	for _, table := range []string{"organizations", "users", "memberships", "projects", "api_keys"} {
		if !columns(table)["deleted_at"] {
			t.Errorf("table %s is missing deleted_at", table)
		}
	}
}
