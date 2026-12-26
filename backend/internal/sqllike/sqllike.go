// Package sqllike builds literal substring patterns for PostgreSQL ILIKE
// searches (`q` query parameter on list endpoints): user input is matched
// case-insensitively as a substring, with the LIKE wildcards `\`, `%` and `_`
// escaped so they only ever match themselves.
package sqllike

import "strings"

// Contains returns an ILIKE pattern matching q as a literal substring
// ("%q%"), escaping LIKE wildcards. Bind it as `column ILIKE $n` (PostgreSQL
// uses `\` as the default escape character).
func Contains(q string) string {
	return "%" + Escape(q) + "%"
}

// Escape escapes LIKE/ILIKE wildcards so user input matches literally.
func Escape(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}
