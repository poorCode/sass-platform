package sqllike_test

import (
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/sqllike"
)

func TestContains(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ in, want string }{
		{"alpha", "%alpha%"},
		{"50%", `%50\%%`},
		{"a_b", `%a\_b%`},
		{`back\slash`, `%back\\slash%`},
		{"", "%%"},
	} {
		if got := sqllike.Contains(tc.in); got != tc.want {
			t.Errorf("Contains(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
