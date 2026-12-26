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
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/apperror"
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

// LimitError maps an invalid limit to the shared callers' 400
// validation_failed with param "limit" (console-api and ops-api services use
// this so every paginated endpoint reports the same error shape).
func LimitError() error {
	return apperror.ValidationFailed("limit", "limit must be between 1 and "+strconv.Itoa(MaxLimit))
}

// CursorError maps an invalid cursor to the shared callers' 400
// validation_failed with param "cursor".
func CursorError() error {
	return apperror.ValidationFailed("cursor", "cursor is invalid")
}

// ParseQueryLimit parses the raw string limit from a query (empty = default)
// and returns LimitError() on malformed/out-of-range input.
func ParseQueryLimit(raw string) (int, error) {
	n, err := ParseLimit(raw)
	if err != nil {
		return 0, LimitError()
	}
	return n, nil
}

// CheckLimit validates a typed limit from a query struct: 0/negative fall back
// to DefaultLimit; values above MaxLimit return LimitError().
func CheckLimit(limit int) (int, error) {
	if limit < 0 || limit > MaxLimit {
		return 0, LimitError()
	}
	if limit == 0 {
		return DefaultLimit, nil
	}
	return limit, nil
}

// DecodeTimeIDCursor decodes an opaque cursor whose raw key is
// "<RFC3339Nano>|<id>" (the shared created_at DESC, id DESC pagination key
// used by console-api and ops-api lists).
func DecodeTimeIDCursor(cursor string) (time.Time, string, error) {
	raw, err := DecodeCursor(cursor)
	if err != nil {
		return time.Time{}, "", err
	}
	return DecodeTimeIDCursorRaw(raw)
}

// DecodeTimeIDCursorRaw decodes the already-unwrapped "<RFC3339Nano>|<id>"
// key (the caller has already run DecodeCursor on the opaque cursor).
func DecodeTimeIDCursorRaw(raw string) (time.Time, string, error) {
	ts, id, ok := strings.Cut(raw, "|")
	if !ok || ts == "" || id == "" {
		return time.Time{}, "", ErrInvalidCursor
	}
	t, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return time.Time{}, "", ErrInvalidCursor
	}
	return t, id, nil
}

// EncodeTimeIDCursor builds the raw "<RFC3339Nano>|<id>" key for
// EncodeCursor (callers pass it to EncodeCursor/PageFrom).
func EncodeTimeIDCursor(t time.Time, id string) string {
	return t.UTC().Format(time.RFC3339Nano) + "|" + id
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
