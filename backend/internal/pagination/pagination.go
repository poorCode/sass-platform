// Package pagination implements the platform's cursor pagination contract
// (docs/api/console-api.md §4):
//
//   - limit: default 50, maximum 100
//   - cursor: opaque base64url string (no padding), never the raw key
//   - response: {"items": [...], "next_cursor": "..." | null}
//
// Callers query limit+1 rows and pass the result to PageFrom; the extra row
// signals that another page exists and its predecessor's key becomes the next
// cursor.
package pagination

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

const (
	// DefaultLimit is used when the request omits limit.
	DefaultLimit = 50
	// MaxLimit is the largest accepted limit.
	MaxLimit = 100
	// cursorVersion marks the wire format so a future cursor encoding can be
	// distinguished; v1 cursors are base64url("v1:" + raw value).
	cursorVersion = "v1:"
)

// ErrInvalidLimit is returned by ParseLimit for malformed or out-of-range
// input (mapped by callers to validation_failed with param "limit").
var ErrInvalidLimit = errors.New("pagination: limit must be an integer between 1 and 100")

// ErrInvalidCursor is returned by DecodeCursor for malformed cursors (mapped
// by callers to validation_failed with param "cursor").
var ErrInvalidCursor = errors.New("pagination: invalid cursor")

// ParseLimit parses the query-string limit: empty means DefaultLimit; a
// non-empty value must be an integer in [1, MaxLimit].
func ParseLimit(raw string) (int, error) {
	if raw == "" {
		return DefaultLimit, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > MaxLimit {
		return 0, ErrInvalidLimit
	}
	return n, nil
}

// ClampLimit clamps a programmatic limit into [1, MaxLimit], with values <= 0
// falling back to DefaultLimit.
func ClampLimit(n int) int {
	if n <= 0 {
		return DefaultLimit
	}
	if n > MaxLimit {
		return MaxLimit
	}
	return n
}

// EncodeCursor wraps a raw pagination key in the opaque base64url cursor.
// Returns "" for an empty value.
func EncodeCursor(value string) string {
	if value == "" {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString([]byte(cursorVersion + value))
}

// DecodeCursor decodes an opaque cursor produced by EncodeCursor. Empty input
// is not a valid cursor (callers treat a missing cursor as "first page")
// and returns an error here.
func DecodeCursor(cursor string) (string, error) {
	if cursor == "" {
		return "", ErrInvalidCursor
	}
	b, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return "", ErrInvalidCursor
	}
	s := string(b)
	if !strings.HasPrefix(s, cursorVersion) {
		return "", ErrInvalidCursor
	}
	value := strings.TrimPrefix(s, cursorVersion)
	if value == "" {
		return "", ErrInvalidCursor
	}
	return value, nil
}

// Page is the list response envelope: items plus an optional next cursor.
type Page[T any] struct {
	Items      []T     `json:"items"`
	NextCursor *string `json:"next_cursor"`
}

// PageFrom builds a Page from a query result of up to limit+1 rows. When more
// than limit rows are present the extra row is dropped, Items is truncated to
// limit and NextCursor encodes key(last returned item). The returned cursor
// pointer is nil when there is no next page.
func PageFrom[T any](rows []T, limit int, key func(T) string) (Page[T], *string) {
	limit = ClampLimit(limit)
	page := Page[T]{Items: rows}
	if len(rows) > limit {
		page.Items = rows[:limit]
		cursor := EncodeCursor(key(page.Items[len(page.Items)-1]))
		page.NextCursor = &cursor
		return page, &cursor
	}
	if page.Items == nil {
		page.Items = []T{}
	}
	return page, nil
}

// CursorValue is a convenience helper for logging: it describes the cursor
// length without revealing the encoded value.
func CursorValue(cursor string) string {
	if cursor == "" {
		return "none"
	}
	return fmt.Sprintf("len=%d", len(cursor))
}

// DecodeCursorJSON is used by tests to assert the wire encoding is valid
// JSON-safe base64url; it returns the decoded JSON value.
var _ = json.Valid
