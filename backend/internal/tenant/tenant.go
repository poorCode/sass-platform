// Package tenant is the tenant-scoped repository base (ADR-0001, T-ISO-06).
//
// A Scope is constructed from the session's current org_id (and optionally a
// project_id); the database handle obtained from NewScoped executes every
// statement with the scope as parameters $1 (org_id) and, for project-level
// scopes, $2 (project_id). Callers write SQL that binds those placeholders:
//
//   - SELECT/UPDATE/DELETE must filter with `org_id = $1` (and
//     `project_id = $2` for a project scope) in the WHERE clause, in every
//     top-level OR branch;
//   - INSERT must have an `org_id` column whose value is `$1` (and a
//     `project_id` column whose value is `$2` for a project scope).
//
// Statements that do not bind the scope this way are refused before reaching
// PostgreSQL, so an unscoped query cannot slip through. SQL comments and
// string literals are ignored during validation; multiple statements are
// rejected.
//
// Cross-tenant rows are simply not visible: lookups return sql.ErrNoRows,
// which callers map to 404 not_found without revealing existence (ADR-0001).
package tenant

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// ErrEmptyOrg is returned by NewScope when org_id is empty.
var ErrEmptyOrg = errors.New("tenant: org_id is required")

// ErrEmptyProject is returned by WithProject when project_id is empty.
var ErrEmptyProject = errors.New("tenant: project_id is required")

// ErrUnscopedSQL is returned by Scoped when a statement does not bind the
// scope parameters in a tenant-filtering position.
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
	if strings.TrimSpace(s.orgID) == "" {
		return Scope{}, ErrEmptyOrg
	}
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

// ValidateScopedSQL reports whether query binds org_id to the scope parameter
// $1 in an org-filtering position.
func ValidateScopedSQL(query string) error {
	return validateSQL(query, false)
}

// ValidateProjectSQL reports whether query binds both org_id to $1 and
// project_id to $2 in filtering positions.
func ValidateProjectSQL(query string) error {
	return validateSQL(query, true)
}

func validateSQL(query string, project bool) error {
	clean := stripSQLNoise(query)
	trimmed := strings.TrimSpace(clean)
	trimmed = strings.TrimRight(trimmed, "; \t\r\n")
	if trimmed == "" {
		return fmt.Errorf("%w: empty statement", ErrUnscopedSQL)
	}
	if strings.Contains(trimmed, ";") {
		return fmt.Errorf("%w: multiple statements are not allowed", ErrUnscopedSQL)
	}
	kw := firstKeyword(trimmed)
	switch kw {
	case "insert":
		return validateInsert(trimmed, project)
	case "select", "update", "delete":
		return validateFilter(trimmed, project)
	default:
		return fmt.Errorf("%w: unsupported statement %q", ErrUnscopedSQL, kw)
	}
}

// stripSQLNoise removes SQL line comments, block comments and single-quoted
// string literals (keeping placeholders and identifiers intact) so validation
// cannot be fooled by text inside comments or literals.
func stripSQLNoise(query string) string {
	var b strings.Builder
	b.Grow(len(query))
	for i := 0; i < len(query); i++ {
		c := query[i]
		switch {
		case c == '-' && i+1 < len(query) && query[i+1] == '-':
			// Line comment to end of line.
			for i < len(query) && query[i] != '\n' {
				i++
			}
			b.WriteByte('\n')
		case c == '/' && i+1 < len(query) && query[i+1] == '*':
			// Block comment.
			i += 2
			for i+1 < len(query) && !(query[i] == '*' && query[i+1] == '/') {
				i++
			}
			i++ // skip '/'
			b.WriteByte(' ')
		case c == '\'':
			// Single-quoted string literal; '' is an escaped quote.
			i++
			for i < len(query) {
				if query[i] == '\'' {
					if i+1 < len(query) && query[i+1] == '\'' {
						i += 2
						continue
					}
					break
				}
				i++
			}
			b.WriteString(" '' ")
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

func firstKeyword(s string) string {
	i := 0
	for i < len(s) && isSpace(s[i]) {
		i++
	}
	j := i
	for j < len(s) && isIdentChar(s[j]) {
		j++
	}
	return strings.ToLower(s[i:j])
}

func isSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v'
}

func isIdentChar(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

// validateFilter checks SELECT/UPDATE/DELETE: the WHERE clause must contain
// `org_id = $1` (and `project_id = $2` for project scopes) in every top-level
// OR branch, so the predicate cannot be neutralised by a tautology or a
// comment.
func validateFilter(sql string, project bool) error {
	whereIdx := indexTopLevelKeyword(sql, "where")
	if whereIdx < 0 {
		return fmt.Errorf("%w: missing WHERE clause", ErrUnscopedSQL)
	}
	whereExpr := topLevelWhereExpr(sql[whereIdx+len("where"):])
	for _, branch := range splitTopLevel(whereExpr, "or") {
		if !hasEqualityPredicate(branch, "org_id", "$1") {
			return fmt.Errorf("%w: WHERE must bind org_id = $1", ErrUnscopedSQL)
		}
		if project && !hasEqualityPredicate(branch, "project_id", "$2") {
			return fmt.Errorf("%w: WHERE must bind project_id = $2", ErrUnscopedSQL)
		}
	}
	return nil
}

// validateInsert checks that the target column list includes org_id (and
// project_id for a project scope) bound to $1 (and $2).
func validateInsert(sql string, project bool) error {
	// Locate the column list and the VALUES list.
	openCols := strings.IndexByte(sql, '(')
	if openCols < 0 {
		return fmt.Errorf("%w: INSERT without column list", ErrUnscopedSQL)
	}
	closeCols := matchParen(sql, openCols)
	if closeCols < 0 {
		return fmt.Errorf("%w: unbalanced INSERT column list", ErrUnscopedSQL)
	}
	rest := sql[closeCols+1:]
	valuesIdx := indexWord(rest, "values")
	if valuesIdx < 0 {
		return fmt.Errorf("%w: INSERT without VALUES", ErrUnscopedSQL)
	}
	rest = rest[valuesIdx+len("values"):]
	openVals := strings.IndexByte(rest, '(')
	if openVals < 0 {
		return fmt.Errorf("%w: INSERT VALUES without expression list", ErrUnscopedSQL)
	}
	closeVals := matchParen(rest, openVals)
	if closeVals < 0 {
		return fmt.Errorf("%w: unbalanced INSERT VALUES list", ErrUnscopedSQL)
	}
	cols := splitTopLevel(sql[openCols+1:closeCols], ",")
	vals := splitTopLevel(rest[openVals+1:closeVals], ",")
	if len(cols) != len(vals) {
		return fmt.Errorf("%w: INSERT column/value count mismatch", ErrUnscopedSQL)
	}
	binding := func(column, placeholder string) bool {
		for i, c := range cols {
			if unquoteIdent(strings.TrimSpace(c)) == column {
				return strings.TrimSpace(vals[i]) == placeholder
			}
		}
		return false
	}
	if !binding("org_id", "$1") {
		return fmt.Errorf("%w: INSERT must set org_id = $1", ErrUnscopedSQL)
	}
	if project && !binding("project_id", "$2") {
		return fmt.Errorf("%w: INSERT must set project_id = $2", ErrUnscopedSQL)
	}
	return nil
}

// hasEqualityPredicate reports whether s contains `column = placeholder`
// (optionally table-qualified) as a top-level `=` comparison.
func hasEqualityPredicate(s, column, placeholder string) bool {
	i := 0
	for i < len(s) {
		start := i
		for i < len(s) && !isIdentChar(s[i]) && s[i] != '.' {
			i++
		}
		if i >= len(s) {
			break
		}
		// Read a dotted identifier chain, e.g. p.org_id.
		idents := readIdentChain(s, &i)
		if len(idents) == 0 {
			i = start + 1
			continue
		}
		last := idents[len(idents)-1]
		if last != column {
			continue
		}
		// Allow optional whitespace and optional type cast, then '=' and the placeholder.
		j := skipSpace(s, i)
		if j < len(s) && s[j] == ':' && j+1 < len(s) && s[j+1] == ':' {
			// Skip a cast on the column side (org_id::text = $1).
			k := j + 2
			for k < len(s) && isIdentChar(s[k]) {
				k++
			}
			j = skipSpace(s, k)
		}
		if j >= len(s) || s[j] != '=' {
			continue
		}
		if j+1 < len(s) && s[j+1] == '=' {
			continue
		}
		k := skipSpace(s, j+1)
		// Placeholder may be cast too ($1::text).
		if strings.HasPrefix(s[k:], placeholder) && !isIdentChar(byteAt(s, k+len(placeholder))) {
			return true
		}
		// Also accept placeholder on the left-hand side ($1 = org_id).
	}
	// Reversed form: $1 = org_id
	return hasReversedPredicate(s, column, placeholder)
}

func hasReversedPredicate(s, column, placeholder string) bool {
	for i := 0; i+len(placeholder) <= len(s); i++ {
		if !strings.HasPrefix(s[i:], placeholder) {
			continue
		}
		if i > 0 && isIdentChar(s[i-1]) {
			continue
		}
		after := i + len(placeholder)
		if isIdentChar(byteAt(s, after)) {
			continue
		}
		j := skipSpace(s, after)
		if j >= len(s) || s[j] != '=' || (j+1 < len(s) && s[j+1] == '=') {
			continue
		}
		k := skipSpace(s, j+1)
		end := k
		for end < len(s) && (isIdentChar(s[end]) || s[end] == '.') {
			end++
		}
		chain := strings.Split(s[k:end], ".")
		if len(chain) > 0 && chain[len(chain)-1] == column {
			return true
		}
	}
	return false
}

// readIdentChain reads a dotted identifier chain at *i (e.g. p.org_id).
func readIdentChain(s string, i *int) []string {
	var idents []string
	for {
		j := *i
		if j < len(s) && s[j] == '"' {
			// Quoted identifier.
			j++
			for j < len(s) && s[j] != '"' {
				j++
			}
			if j < len(s) {
				j++
			}
			idents = append(idents, s[*i+1:j-1])
			*i = j
		} else {
			start := j
			for j < len(s) && isIdentChar(s[j]) {
				j++
			}
			if j == start {
				return idents
			}
			idents = append(idents, strings.ToLower(s[start:j]))
			*i = j
		}
		if *i < len(s) && s[*i] == '.' {
			*i++
			continue
		}
		break
	}
	return idents
}

// indexTopLevelKeyword finds a keyword outside parentheses.
func indexTopLevelKeyword(s, keyword string) int {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		}
		if depth == 0 && i+len(keyword) <= len(s) && strings.EqualFold(s[i:i+len(keyword)], keyword) {
			beforeOK := i == 0 || !isIdentChar(s[i-1])
			after := i + len(keyword)
			afterOK := after >= len(s) || !isIdentChar(s[after])
			if beforeOK && afterOK {
				return i
			}
		}
	}
	return -1
}

// indexWord finds a word outside parentheses.
func indexWord(s, word string) int { return indexTopLevelKeyword(s, word) }

// topLevelWhereExpr returns the WHERE expression up to a top-level
// ORDER/GROUP/LIMIT/OFFSET/FOR/RETURNING clause.
func topLevelWhereExpr(s string) string {
	for _, kw := range []string{"order", "group", "limit", "offset", "for", "returning"} {
		if idx := indexTopLevelKeyword(s, kw); idx >= 0 {
			s = s[:idx]
		}
	}
	return s
}

// splitTopLevel splits s at top-level occurrences of keyword (case-insensitive,
// outside parentheses). For "," it splits on the single character.
func splitTopLevel(s, sep string) []string {
	var parts []string
	depth := 0
	start := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		}
		if depth != 0 {
			continue
		}
		if sep == "," {
			if s[i] == ',' {
				parts = append(parts, s[start:i])
				start = i + 1
			}
			continue
		}
		if i+len(sep) <= len(s) && strings.EqualFold(s[i:i+len(sep)], sep) {
			beforeOK := i == 0 || !isIdentChar(s[i-1])
			after := i + len(sep)
			afterOK := after >= len(s) || !isIdentChar(s[after])
			if beforeOK && afterOK {
				parts = append(parts, s[start:i])
				start = after
				i = after - 1
			}
		}
	}
	return append(parts, s[start:])
}

func matchParen(s string, open int) int {
	depth := 0
	for i := open; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func skipSpace(s string, i int) int {
	for i < len(s) && isSpace(s[i]) {
		i++
	}
	return i
}

func byteAt(s string, i int) byte {
	if i < 0 || i >= len(s) {
		return 0
	}
	return s[i]
}

func unquoteIdent(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		return s[1 : len(s)-1]
	}
	return strings.ToLower(s)
}

// Execer is the subset of *sql.DB / *sql.Tx the repository base uses.
type Execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Scoped wraps a database handle with a fixed Scope. Every statement is
// validated to bind the tenant predicate and has the scope parameters
// prepended (org_id as $1, project_id as $2 for project scopes).
type Scoped struct {
	db    Execer
	scope Scope
}

// NewScoped returns a tenant-scoped handle bound to scope. It is the only way
// to obtain query access in the tenant repository base; there is no unscoped
// constructor (ADR-0001). A zero Scope (empty org_id) is refused by every
// method.
func NewScoped(db Execer, scope Scope) *Scoped {
	return &Scoped{db: db, scope: scope}
}

// Scope returns the scope this handle is bound to.
func (s *Scoped) Scope() Scope { return s.scope }

func (s *Scoped) validate(query string) error {
	if strings.TrimSpace(s.scope.OrgID()) == "" {
		return ErrEmptyOrg
	}
	if s.scope.IsProject() {
		return validateSQL(query, true)
	}
	return validateSQL(query, false)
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
