package catalog_test

import (
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/catalog"
)

// T-CAT-03: the model lifecycle state machine (docs/data/model-catalog.md §5,
// docs/architecture/ops-console.md §4.5):
//
//	active ↔ disabled
//	active → deprecated
//	deprecated → active | retired
//	retired is terminal
func TestAllowedTransition_FullTable(t *testing.T) {
	t.Parallel()
	statuses := []string{"active", "disabled", "deprecated", "retired"}
	allowed := map[[2]string]bool{
		{"active", "disabled"}:    true,
		{"disabled", "active"}:    true,
		{"active", "deprecated"}:  true,
		{"deprecated", "active"}:  true,
		{"deprecated", "retired"}: true,
	}
	for _, from := range statuses {
		for _, to := range statuses {
			want := allowed[[2]string{from, to}]
			if got := catalog.AllowedTransition(from, to); got != want {
				t.Errorf("AllowedTransition(%q, %q) = %v, want %v", from, to, got, want)
			}
		}
	}
	// Unknown statuses are never valid transitions.
	if catalog.AllowedTransition("bogus", "active") || catalog.AllowedTransition("active", "bogus") {
		t.Error("unknown status must not be a valid transition")
	}
}

func TestValidStatus(t *testing.T) {
	t.Parallel()
	for _, s := range []string{"active", "disabled", "deprecated", "retired"} {
		if !catalog.ValidStatus(s) {
			t.Errorf("ValidStatus(%q) = false, want true", s)
		}
	}
	for _, s := range []string{"", "ACTIVE", "deleted", "bogus"} {
		if catalog.ValidStatus(s) {
			t.Errorf("ValidStatus(%q) = true, want false", s)
		}
	}
}

// T-CAT-03: retired requires the notice period elapsed since deprecated_at.
func TestRetireAllowed(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 6, 30, 12, 0, 0, 0, time.UTC)
	dep := now.Add(-31 * 24 * time.Hour)
	exact := now.Add(-30 * 24 * time.Hour)
	recent := now.Add(-29 * 24 * time.Hour)

	cases := []struct {
		name         string
		deprecatedAt *time.Time
		noticeDays   int
		want         bool
	}{
		{"30 days elapsed", &dep, 30, true},
		{"exactly 30 days", &exact, 30, true},
		{"29 days not enough", &recent, 30, false},
		{"zero notice days allows immediate", &recent, 0, true},
		{"custom 7 day notice", &recent, 7, true},
		{"nil deprecated_at never allowed", nil, 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := catalog.RetireAllowed(tc.deprecatedAt, now, tc.noticeDays); got != tc.want {
				t.Errorf("RetireAllowed = %v, want %v", got, tc.want)
			}
		})
	}
}

// T-CAT-02: linking price versions produces non-overlapping half-open
// intervals [effective_from, effective_to): each row closes at the next row's
// effective_from, the last stays open-ended; input order does not matter.
func TestLinkPriceIntervals(t *testing.T) {
	t.Parallel()
	jan := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	mar := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	jun := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	longGap := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)

	// Deliberately unsorted with stale EffectiveTo values: linking recomputes
	// every boundary and never keeps stale closing times.
	in := []catalog.Price{
		{InputPrice: 300, EffectiveFrom: jun, EffectiveTo: &longGap},
		{InputPrice: 100, EffectiveFrom: jan, EffectiveTo: &longGap},
		{InputPrice: 200, EffectiveFrom: mar, EffectiveTo: &longGap},
	}
	got := catalog.LinkPriceIntervals(in)
	if len(got) != 3 {
		t.Fatalf("len = %d, want 3", len(got))
	}
	wantFrom := []time.Time{jan, mar, jun}
	wantTo := []*time.Time{&mar, &jun, nil}
	for i := range got {
		if !got[i].EffectiveFrom.Equal(wantFrom[i]) {
			t.Errorf("row %d from = %v, want %v", i, got[i].EffectiveFrom, wantFrom[i])
		}
		switch {
		case wantTo[i] == nil && got[i].EffectiveTo != nil:
			t.Errorf("row %d to = %v, want nil", i, *got[i].EffectiveTo)
		case wantTo[i] != nil && (got[i].EffectiveTo == nil || !got[i].EffectiveTo.Equal(*wantTo[i])):
			t.Errorf("row %d to = %v, want %v", i, got[i].EffectiveTo, *wantTo[i])
		}
	}
	if got[0].InputPrice != 100 || got[1].InputPrice != 200 || got[2].InputPrice != 300 {
		t.Errorf("amounts out of order: %+v", got)
	}
	// The caller's slice is not modified.
	if in[0].EffectiveTo == nil || !in[0].EffectiveTo.Equal(longGap) {
		t.Errorf("input slice modified: %+v", in[0])
	}
	// Intervals stay half-open and non-overlapping: row i's end == row i+1's start.
	for i := 0; i < len(got)-1; i++ {
		if got[i].EffectiveTo == nil || !got[i].EffectiveTo.Equal(got[i+1].EffectiveFrom) {
			t.Errorf("interval %d is not contiguous: to=%v next from=%v", i, got[i].EffectiveTo, got[i+1].EffectiveFrom)
		}
	}
	// Empty and single-version inputs.
	if got := catalog.LinkPriceIntervals(nil); len(got) != 0 {
		t.Errorf("nil input returned %d rows", len(got))
	}
	single := catalog.LinkPriceIntervals([]catalog.Price{{EffectiveFrom: jan, EffectiveTo: &mar}})
	if len(single) != 1 || single[0].EffectiveTo != nil {
		t.Errorf("single version must be open-ended: %+v", single)
	}
}
