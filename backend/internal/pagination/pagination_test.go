package pagination_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/pagination"
)

func TestParseLimit_DefaultsAndBounds(t *testing.T) {
	t.Parallel()
	if got, err := pagination.ParseLimit(""); err != nil || got != 50 {
		t.Fatalf("ParseLimit(\"\") = (%d, %v), want (50, nil)", got, err)
	}
	if got, err := pagination.ParseLimit("25"); err != nil || got != 25 {
		t.Fatalf("ParseLimit(\"25\") = (%d, %v), want (25, nil)", got, err)
	}
	if got, err := pagination.ParseLimit("100"); err != nil || got != 100 {
		t.Fatalf("ParseLimit(\"100\") = (%d, %v), want (100, nil)", got, err)
	}
	// Above the maximum is rejected.
	for _, raw := range []string{"101", "-1", "0", "abc", "1.5", " 5"} {
		if _, err := pagination.ParseLimit(raw); err == nil {
			t.Errorf("ParseLimit(%q) = nil error, want validation error", raw)
		}
	}
}

func TestClampLimit(t *testing.T) {
	t.Parallel()
	cases := map[int]int{0: 50, -3: 50, 1: 1, 50: 50, 100: 100, 101: 100, 999: 100}
	for in, want := range cases {
		if got := pagination.ClampLimit(in); got != want {
			t.Errorf("ClampLimit(%d) = %d, want %d", in, got, want)
		}
	}
}

func TestEncodeDecodeCursor_RoundTripAndOpaque(t *testing.T) {
	t.Parallel()
	value := "2026-12-25T10:00:00.123456Z|key_01HZY4V7CQ3G8K5N2M9T1R6S5B"
	cursor := pagination.EncodeCursor(value)
	if cursor == "" {
		t.Fatal("EncodeCursor returned empty string")
	}
	if strings.ContainsAny(cursor, "+/=") {
		t.Fatalf("cursor %q is not opaque base64url (no padding, no +/)", cursor)
	}
	if strings.Contains(cursor, "2026-") || strings.Contains(cursor, "key_") {
		t.Fatalf("cursor %q leaks the raw value", cursor)
	}
	got, err := pagination.DecodeCursor(cursor)
	if err != nil {
		t.Fatalf("DecodeCursor: %v", err)
	}
	if got != value {
		t.Fatalf("decode = %q, want %q", got, value)
	}
}

func TestDecodeCursor_RejectsInvalid(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		"!!!not-base64!!!",
		"aGVsbG8",                   // valid base64url but not our cursor envelope (no version marker)
		pagination.EncodeCursor(""), // empty value is not a valid cursor
	} {
		if _, err := pagination.DecodeCursor(raw); err == nil {
			t.Errorf("DecodeCursor(%q) = nil error, want error", raw)
		}
	}
}

func TestPage_JSONShape(t *testing.T) {
	t.Parallel()
	type item struct {
		ID string `json:"id"`
	}
	p := pagination.Page[item]{Items: []item{{ID: "a"}}}
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"items":[{"id":"a"}],"next_cursor":null}` {
		t.Fatalf("Page JSON = %s, want items + null next_cursor", b)
	}

	cursor := pagination.EncodeCursor("x")
	p2 := pagination.Page[item]{Items: []item{}, NextCursor: &cursor}
	b, err = json.Marshal(p2)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"items":[],"next_cursor":"`+cursor+`"}` {
		t.Fatalf("Page JSON = %s", b)
	}
}

func TestPageFromItems_BuildsNextCursorOnlyWhenMore(t *testing.T) {
	t.Parallel()
	type item struct{ ID string }

	key := func(i item) string { return i.ID }

	// Fewer items than the limit: no next cursor.
	items := []item{{"a"}, {"b"}}
	p, next := pagination.PageFrom(items, 5, key)
	if next != nil || len(p.Items) != 2 {
		t.Fatalf("PageFrom(2 items, limit 5): next=%v items=%d, want no cursor", next, len(p.Items))
	}

	// Callers query limit+1 rows: the extra row means there is a next page and
	// is dropped from Items; the cursor is the key of the last returned item.
	more := []item{{"a"}, {"b"}, {"c"}}
	p, next = pagination.PageFrom(more, 2, key)
	if next == nil {
		t.Fatal("PageFrom(3 items, limit 2): want a next cursor")
	}
	if len(p.Items) != 2 {
		t.Fatalf("PageFrom returned %d items, want 2", len(p.Items))
	}
	if p.NextCursor == nil || *p.NextCursor != *next {
		t.Fatalf("NextCursor = %v, want %v", p.NextCursor, next)
	}
	raw, err := pagination.DecodeCursor(*next)
	if err != nil {
		t.Fatalf("decode next cursor: %v", err)
	}
	if raw != "b" {
		t.Fatalf("next cursor value = %q, want last returned item id %q", raw, "b")
	}
}

// Review B2: shared error/limit/cursor helpers produce one consistent
// validation_failed shape for console-api and ops-api lists.
func TestSharedErrorAndCursorHelpers(t *testing.T) {
	t.Parallel()
	// CheckLimit: 0/negative → default, above max → limit error.
	if got, err := pagination.CheckLimit(0); err != nil || got != 50 {
		t.Fatalf("CheckLimit(0) = (%d, %v), want (50, nil)", got, err)
	}
	if got, err := pagination.CheckLimit(100); err != nil || got != 100 {
		t.Fatalf("CheckLimit(100) = (%d, %v), want (100, nil)", got, err)
	}
	if _, err := pagination.CheckLimit(101); err == nil {
		t.Fatal("CheckLimit(101) = nil error, want limit error")
	}
	// ParseQueryLimit: empty → default; invalid → limit error.
	if got, err := pagination.ParseQueryLimit(""); err != nil || got != 50 {
		t.Fatalf("ParseQueryLimit(\"\") = (%d, %v)", got, err)
	}
	if _, err := pagination.ParseQueryLimit("abc"); err == nil {
		t.Fatal("ParseQueryLimit(abc) = nil error")
	}
	// Time-ID cursor round trip: encode raw → opaque → decode back.
	ts := time.Date(2026, 12, 25, 10, 0, 0, 123456000, time.UTC)
	cur := pagination.EncodeCursor(pagination.EncodeTimeIDCursor(ts, "prj_1"))
	gotTS, gotID, err := pagination.DecodeTimeIDCursor(cur)
	if err != nil || !gotTS.Equal(ts) || gotID != "prj_1" {
		t.Fatalf("DecodeTimeIDCursor = (%v, %q, %v)", gotTS, gotID, err)
	}
	if _, _, err := pagination.DecodeTimeIDCursor("not-a-cursor"); err == nil {
		t.Fatal("DecodeTimeIDCursor(invalid) = nil error")
	}
	// Error helpers name the offending param.
	for _, err := range []error{pagination.LimitError(), pagination.CursorError()} {
		var aerr *apperror.Error
		if !errors.As(err, &aerr) || aerr.Code != "validation_failed" || aerr.Param == nil {
			t.Fatalf("err = %v, want validation_failed with param", err)
		}
	}
}
