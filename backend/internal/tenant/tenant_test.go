package tenant_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/tenant"
)

// seed creates two orgs (org_a with two projects, org_b with one) to prove
// cross-tenant isolation at the repository seam.
func seed(t *testing.T, db *sql.DB) {
	t.Helper()
	for _, q := range []string{
		`INSERT INTO organizations (id, name) VALUES ('org_a', 'A'), ('org_b', 'B')`,
		`INSERT INTO projects (id, org_id, name) VALUES ('prj_a1', 'org_a', 'one'), ('prj_a2', 'org_a', 'two'), ('prj_b1', 'org_b', 'one')`,
		`INSERT INTO api_keys (key_id, org_id, project_id, name, key_hash, last4, created_by)
			VALUES ('key_a1', 'org_a', 'prj_a1', 'k1', 'hash_a1', 'aaaa', 'usr_1'),
			       ('key_a2', 'org_a', 'prj_a2', 'k2', 'hash_a2', 'aaaa', 'usr_1'),
			       ('key_b1', 'org_b', 'prj_b1', 'k1', 'hash_b1', 'bbbb', 'usr_2')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
}

func TestNewScope_RequiresOrgID(t *testing.T) {
	t.Parallel()
	if _, err := tenant.NewScope(""); err == nil {
		t.Fatal("NewScope(\"\") returned nil error, want org_id required")
	}
	s, err := tenant.NewScope("org_a")
	if err != nil {
		t.Fatalf("NewScope(org_a): %v", err)
	}
	if s.OrgID() != "org_a" || s.IsProject() {
		t.Fatalf("scope = org %q project-flag %v, want org_a org-level", s.OrgID(), s.IsProject())
	}
	if _, err := s.WithProject(""); err == nil {
		t.Fatal("WithProject(\"\") returned nil error")
	}
	ps, err := s.WithProject("prj_a1")
	if err != nil {
		t.Fatalf("WithProject: %v", err)
	}
	if ps.OrgID() != "org_a" || ps.ProjectID() != "prj_a1" || !ps.IsProject() {
		t.Fatalf("project scope = (%q, %q, %v)", ps.OrgID(), ps.ProjectID(), ps.IsProject())
	}
}

func TestScoped_OrgScopeInjectsOrgIDAsArg1(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	seed(t, db)
	ctx := context.Background()

	scopeA, _ := tenant.NewScope("org_a")
	scopeB, _ := tenant.NewScope("org_b")
	qA := tenant.NewScoped(db, scopeA)
	qB := tenant.NewScoped(db, scopeB)

	// $1 is injected from the scope; the same query returns only the caller's rows.
	var countA, countB int
	if err := qA.QueryRow(ctx, `SELECT count(*) FROM projects WHERE org_id = $1`).Scan(&countA); err != nil {
		t.Fatalf("scopeA count: %v", err)
	}
	if countA != 2 {
		t.Fatalf("scopeA sees %d projects, want 2", countA)
	}
	if err := qB.QueryRow(ctx, `SELECT count(*) FROM projects WHERE org_id = $1`).Scan(&countB); err != nil {
		t.Fatalf("scopeB count: %v", err)
	}
	if countB != 1 {
		t.Fatalf("scopeB sees %d projects, want 1", countB)
	}
}

func TestScoped_ProjectScopeInjectsOrgAndProjectAsArgs1And2(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	seed(t, db)
	ctx := context.Background()

	scopeA, _ := tenant.NewScope("org_a")
	psA1, _ := scopeA.WithProject("prj_a1")
	q := tenant.NewScoped(db, psA1)

	var keys int
	if err := q.QueryRow(ctx, `SELECT count(*) FROM api_keys WHERE org_id = $1 AND project_id = $2`).Scan(&keys); err != nil {
		t.Fatalf("project scope count: %v", err)
	}
	if keys != 1 {
		t.Fatalf("project scope sees %d api_keys, want 1 (only prj_a1)", keys)
	}
}

func TestScoped_CrossTenantRowIsNotFound(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	seed(t, db)
	ctx := context.Background()

	scopeA, _ := tenant.NewScope("org_a")
	q := tenant.NewScoped(db, scopeA)

	// org_a asks for org_b's project by id: no row (callers map sql.ErrNoRows
	// to 404 not_found, never revealing that the row exists).
	var name string
	err := q.QueryRow(ctx, `SELECT name FROM projects WHERE org_id = $1 AND id = $2`, "prj_b1").Scan(&name)
	if !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("cross-tenant lookup err = %v, want sql.ErrNoRows", err)
	}
}

func TestScoped_ExecInjectsScopeAndCannotTouchOtherTenants(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	seed(t, db)
	ctx := context.Background()

	scopeA, _ := tenant.NewScope("org_a")
	qA := tenant.NewScoped(db, scopeA)

	// The INSERT has no literal org_id parameter; scope injects $1 = org_a.
	if _, err := qA.Exec(ctx,
		`INSERT INTO projects (id, org_id, name) VALUES ($2, $1, $3)`,
		"prj_a3", "three"); err != nil {
		t.Fatalf("scoped insert: %v", err)
	}

	// Updating org_b's project through org_a's scope affects zero rows.
	res, err := qA.Exec(ctx,
		`UPDATE projects SET name = 'hacked' WHERE org_id = $1 AND id = $2`, "prj_b1")
	if err != nil {
		t.Fatalf("scoped update: %v", err)
	}
	if n, _ := res.RowsAffected(); n != 0 {
		t.Fatalf("cross-tenant update affected %d rows, want 0", n)
	}
	var name string
	if err := db.QueryRow(`SELECT name FROM projects WHERE id = 'prj_b1'`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	if name != "one" {
		t.Fatalf("org_b project was modified through scopeA: %q", name)
	}

	// Deleting org_b's project through org_a's scope also affects zero rows.
	res, err = qA.Exec(ctx, `DELETE FROM projects WHERE org_id = $1 AND id = $2`, "prj_b1")
	if err != nil {
		t.Fatalf("scoped delete: %v", err)
	}
	if n, _ := res.RowsAffected(); n != 0 {
		t.Fatalf("cross-tenant delete affected %d rows, want 0", n)
	}
}

func TestScoped_RefusesSQLWithoutScopePredicate(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	seed(t, db)
	ctx := context.Background()

	scopeA, _ := tenant.NewScope("org_a")
	q := tenant.NewScoped(db, scopeA)

	// The repository base refuses unscoped statements before execution: no
	// code path bypasses the tenant predicate (ADR-0001, T-ISO-06).
	if _, err := q.Exec(ctx, `DELETE FROM projects WHERE id = $1`, "prj_b1"); err == nil {
		t.Fatal("Exec accepted a query without an org_id predicate")
	}
	var n int
	if err := q.QueryRow(ctx, `SELECT count(*) FROM api_keys`).Scan(&n); err == nil {
		t.Fatal("QueryRow accepted a query without an org_id predicate")
	}
	// A project-level scope additionally requires a project_id predicate.
	scopeA, _ = tenant.NewScope("org_a")
	ps, _ := scopeA.WithProject("prj_a1")
	pq := tenant.NewScoped(db, ps)
	if err := pq.QueryRow(ctx, `SELECT count(*) FROM api_keys WHERE org_id = $1`).Scan(&n); err == nil {
		t.Fatal("project scope accepted a query without a project_id predicate")
	}
}

func TestScoped_QueryReturnsRowsInScope(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	seed(t, db)
	ctx := context.Background()

	scopeA, _ := tenant.NewScope("org_a")
	q := tenant.NewScoped(db, scopeA)
	rows, err := q.Query(ctx, `SELECT id FROM projects WHERE org_id = $1 ORDER BY id`)
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if len(ids) != 2 || ids[0] != "prj_a1" || ids[1] != "prj_a2" {
		t.Fatalf("scoped query returned %v, want [prj_a1 prj_a2]", ids)
	}
}

func TestScoped_ArgsPrefixAndValidation(t *testing.T) {
	t.Parallel()
	scope, _ := tenant.NewScope("org_a")
	if got := scope.Args("x"); len(got) != 2 || got[0] != "org_a" || got[1] != "x" {
		t.Fatalf("org Args = %v, want [org_a x]", got)
	}
	ps, _ := scope.WithProject("prj_a1")
	if got := ps.Args("x"); len(got) != 3 || got[0] != "org_a" || got[1] != "prj_a1" || got[2] != "x" {
		t.Fatalf("project Args = %v, want [org_a prj_a1 x]", got)
	}
	if err := tenant.ValidateScopedSQL(`SELECT * FROM users`); err == nil {
		t.Fatal("ValidateScopedSQL accepted SQL without org_id")
	}
	if err := tenant.ValidateScopedSQL(`SELECT * FROM projects WHERE org_id = $1`); err != nil {
		t.Fatalf("ValidateScopedSQL rejected scoped SQL: %v", err)
	}
	if err := tenant.ValidateProjectSQL(`SELECT * FROM api_keys WHERE org_id = $1`); err == nil {
		t.Fatal("ValidateProjectSQL accepted SQL without project_id")
	}
	if err := tenant.ValidateProjectSQL(`SELECT * FROM api_keys WHERE org_id = $1 AND project_id = $2`); err != nil {
		t.Fatalf("ValidateProjectSQL rejected project-scoped SQL: %v", err)
	}
}

func TestValidateScopedSQL_RejectsBypassAttempts(t *testing.T) {
	t.Parallel()
	bypass := []string{
		`SELECT * FROM projects /* org_id */ WHERE id = $2`,
		`SELECT * FROM projects -- org_id = $1` + "\n" + `WHERE id = $2`,
		`SELECT * FROM projects WHERE org_id = org_id AND id = $2`,
		`SELECT * FROM projects WHERE org_id != $1 AND id = $2`,
		`SELECT * FROM projects WHERE '$1' = 'org_id' AND id = $2`,
		`SELECT * FROM projects WHERE id = $2 OR org_id = 'x'`,
		`SELECT 1; DELETE FROM projects WHERE org_id = $1`,
		`UPDATE projects SET name = 'x' WHERE id = $1`,
		`DELETE FROM projects`,
	}
	for _, q := range bypass {
		if err := tenant.ValidateScopedSQL(q); err == nil {
			t.Errorf("ValidateScopedSQL accepted bypass query: %s", q)
		}
	}
	valid := []string{
		`SELECT count(*) FROM projects WHERE org_id = $1`,
		`SELECT name FROM projects WHERE org_id = $1 AND id = $2`,
		`SELECT name FROM projects WHERE org_id = $1 ORDER BY name`,
		`SELECT p.name FROM projects p WHERE p.org_id = $1 AND p.id = $2`,
		`SELECT name FROM projects WHERE $1 = org_id AND id = $2`,
		`UPDATE projects SET name = 'x' WHERE org_id = $1 AND id = $2`,
		`DELETE FROM projects WHERE org_id = $1 AND id = $2`,
		`INSERT INTO projects (id, org_id, name) VALUES ($2, $1, $3)`,
		`SELECT count(*) FROM projects WHERE (org_id = $1 AND status = 'active') OR (org_id = $1 AND status = 'archived')`,
	}
	for _, q := range valid {
		if err := tenant.ValidateScopedSQL(q); err != nil {
			t.Errorf("ValidateScopedSQL rejected valid query %s: %v", q, err)
		}
	}
}

func TestValidateProjectSQL_RequiresBothBindings(t *testing.T) {
	t.Parallel()
	if err := tenant.ValidateProjectSQL(`SELECT * FROM api_keys WHERE org_id = $1 AND project_id = $2`); err != nil {
		t.Fatalf("valid project query rejected: %v", err)
	}
	bad := []string{
		`SELECT * FROM api_keys WHERE org_id = $1`,
		`SELECT * FROM api_keys WHERE org_id = $1 AND project_id = $3`,
		`SELECT * FROM api_keys WHERE org_id = $1 OR project_id = 'x'`,
		`INSERT INTO api_keys (key_id, org_id, name) VALUES ($2, $1, $3)`,
	}
	for _, q := range bad {
		if err := tenant.ValidateProjectSQL(q); err == nil {
			t.Errorf("ValidateProjectSQL accepted bad query: %s", q)
		}
	}
}

func TestScoped_ZeroScopeIsRefused(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	seed(t, db)
	ctx := context.Background()

	q := tenant.NewScoped(db, tenant.Scope{})
	if _, err := q.Exec(ctx, `DELETE FROM projects WHERE org_id = $1`, "org_a"); !errors.Is(err, tenant.ErrEmptyOrg) {
		t.Fatalf("Exec with zero scope err = %v, want ErrEmptyOrg", err)
	}
	if err := q.QueryRow(ctx, `SELECT count(*) FROM projects WHERE org_id = $1`).Scan(new(int)); !errors.Is(err, tenant.ErrEmptyOrg) {
		t.Fatalf("QueryRow with zero scope err = %v, want ErrEmptyOrg", err)
	}
}

func TestScoped_BypassSQLIsRefusedBeforeExecution(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	seed(t, db)
	ctx := context.Background()

	scopeA, _ := tenant.NewScope("org_a")
	qA := tenant.NewScoped(db, scopeA)
	var n int
	if err := qA.QueryRow(ctx, `SELECT count(*) FROM projects /* org_id */ WHERE id = 'prj_b1'`).Scan(&n); err == nil {
		t.Fatal("comment-injected bypass query was executed")
	}
	if err := qA.QueryRow(ctx, `SELECT count(*) FROM projects WHERE org_id = org_id`).Scan(&n); err == nil {
		t.Fatal("tautology bypass query was executed")
	}
}
