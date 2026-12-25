// Package tenant is the tenant-scoped repository base (ADR-0001, T-ISO-06).
//
// A Scope is constructed from the session's current org_id (and optionally a
// project_id); the database handle obtained from NewScoped executes every
// statement with the scope as parameters $1 (org_id) and, for project-level
// scopes, $2 (project_id). Callers write SQL that references those placeholders;
// statements mentioning no org_id (or project_id for a project scope) are
// refused before reaching PostgreSQL, so an unscoped query cannot slip through.
//
// Cross-tenant rows are simply not visible: lookups return sql.ErrNoRows,
// which callers map to 404 not_found without revealing existence (ADR-0001).
package tenant

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// ErrEmptyOrg is returned by NewScope when org_id is empty.
var ErrEmptyOrg = errors.New("tenant: org_id is required")

// ErrEmptyProject is returned by WithProject when project_id is empty.
var ErrEmptyProject = errors.New("tenant: project_id is required")

// ErrUnscopedSQL is returned by Scoped when a statement does not reference the
// scope predicate (org_id, and project_id for project scopes).
var ErrUnscopedSQL = errors.New("tenant: statement is not scoped to the tenant context")

// Scope is an immutable tenant context: always an org, optionally a project.
type Scope struct {
	orgID     string
	projectID string
}

// NewScope returns an org-level scope. The org_id must be non-empty.
func NewScope(orgID string) (Scope, error) {
	if strings.TrimSpace(orgID) == "" {
		return Scope{}, ErrEmptyOrg
	}
	return Scope{orgID: orgID}, nil
}

// WithProject narrows the scope to a single project inside the same org.
func (s Scope) WithProject(projectID string) (Scope, error) {
	if strings.TrimSpace(projectID) == "" {
		return Scope{}, ErrEmptyProject
	}
	return Scope{orgID: s.orgID, projectID: projectID}, nil
}

// OrgID returns the scope's organization ID.
func (s Scope) OrgID() string { return s.orgID }

// ProjectID returns the scope's project ID, or "" for an org-level scope.
func (s Scope) ProjectID() string { return s.projectID }

// IsProject reports whether the scope is narrowed to a project.
func (s Scope) IsProject() bool { return s.projectID != "" }

// Args prepends the scope's parameters to extra. For an org scope the
// arguments become [orgID, extra...]; for a project scope they become
// [orgID, projectID, extra...].
func (s Scope) Args(extra ...any) []any {
	out := make([]any, 0, len(extra)+2)
	out = append(out, s.orgID)
	if s.projectID != "" {
		out = append(out, s.projectID)
	}
	return append(out, extra...)
}

var (
	orgPredicateRe     = regexp.MustCompile(`(?i)\borg_id\b`)
	projectPredicateRe = regexp.MustCompile(`(?i)\bproject_id\b`)
)

// ValidateScopedSQL reports whether query references org_id (the tenant
// predicate every tenant-scoped statement must carry).
func ValidateScopedSQL(query string) error {
	if !orgPredicateRe.MatchString(query) {
		return fmt.Errorf("%w: missing org_id predicate", ErrUnscopedSQL)
	}
	return nil
}

// ValidateProjectSQL reports whether query references both org_id and
// project_id (required for project-level statements).
func ValidateProjectSQL(query string) error {
	if !orgPredicateRe.MatchString(query) || !projectPredicateRe.MatchString(query) {
		return fmt.Errorf("%w: missing org_id/project_id predicate", ErrUnscopedSQL)
	}
	return nil
}

// Execer is the subset of *sql.DB / *sql.Tx the repository base uses.
type Execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Scoped wraps a database handle with a fixed Scope. Every statement is
// validated to carry the tenant predicate and has the scope parameters
// prepended (org_id as $1, project_id as $2 for project scopes).
type Scoped struct {
	db    Execer
	scope Scope
}

// NewScoped returns a tenant-scoped handle bound to scope. It is the only way
// to obtain query access in the tenant repository base; there is no unscoped
// constructor (ADR-0001).
func NewScoped(db Execer, scope Scope) *Scoped {
	return &Scoped{db: db, scope: scope}
}

// Scope returns the scope this handle is bound to.
func (s *Scoped) Scope() Scope { return s.scope }

func (s *Scoped) validate(query string) error {
	if s.scope.IsProject() {
		return ValidateProjectSQL(query)
	}
	return ValidateScopedSQL(query)
}

// Exec runs an INSERT/UPDATE/DELETE with the scope parameters prepended.
func (s *Scoped) Exec(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if err := s.validate(query); err != nil {
		return nil, err
	}
	return s.db.ExecContext(ctx, query, s.scope.Args(args...)...)
}

// Query runs a SELECT with the scope parameters prepended.
func (s *Scoped) Query(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if err := s.validate(query); err != nil {
		return nil, err
	}
	return s.db.QueryContext(ctx, query, s.scope.Args(args...)...)
}

// Row is a single-row query result whose Scan reports a validation failure
// (unscoped SQL) instead of panicking.
type Row struct {
	row *sql.Row
	err error
}

// Scan copies the columns into dest, or returns the validation error.
func (r *Row) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	return r.row.Scan(dest...)
}

// QueryRow runs a single-row SELECT with the scope parameters prepended.
func (s *Scoped) QueryRow(ctx context.Context, query string, args ...any) *Row {
	if err := s.validate(query); err != nil {
		return &Row{err: err}
	}
	return &Row{row: s.db.QueryRowContext(ctx, query, s.scope.Args(args...)...)}
}
