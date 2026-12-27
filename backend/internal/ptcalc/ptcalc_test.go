package ptcalc_test

import (
	"math"
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/ptcalc"
)

func int64Ptr(v int64) *int64 { return &v }

// T-PQ-10 (pt discount calc): the pt unit price of a component is
// price × multiplier / 1e6 with integer half-up rounding.
func TestDiscount_HalfUpPerComponent(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		amount     int64
		multiplier int64
		want       int64
	}{
		{"default multiplier is identity", 1_000_000, 1_000_000, 1_000_000},
		{"exact multiplication", 1_000_000, 1_500_000, 1_500_000},
		{"fractional precision kept", 250_000, 1_500_000, 375_000},
		{"half rounds up", 1, 500_000, 1},
		{"just below half rounds down", 1, 499_999, 0},
		{"round half up at odd product", 3, 500_000, 2},  // 1.5 -> 2
		{"round half up at even product", 5, 300_000, 2}, // 1.5 -> 2
		{"round down below half", 5, 299_999, 1},         // 1.499995 -> 1
		{"cache read discount", 250_000, 800_000, 200_000},
		{"zero amount", 0, 1_250_000, 0},
		{"zero multiplier is non-budget", 9_999_999, 0, 0},
		{"negative amount treated as zero", -1_000_000, 1_500_000, 0},
		{"negative multiplier treated as zero", 1_000_000, -1, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ptcalc.Discount(tc.amount, tc.multiplier); got != tc.want {
				t.Fatalf("Discount(%d, %d) = %d, want %d", tc.amount, tc.multiplier, got, tc.want)
			}
		})
	}
}

// T-PQ-10: nil price components (no price / unset optional price) stay nil.
func TestDiscountPtr_NilPriceStaysNil(t *testing.T) {
	t.Parallel()
	if got := ptcalc.DiscountPtr(nil, 1_500_000); got != nil {
		t.Fatalf("DiscountPtr(nil) = %v, want nil", *got)
	}
	got := ptcalc.DiscountPtr(int64Ptr(250_000), 1_500_000)
	if got == nil || *got != 375_000 {
		t.Fatalf("DiscountPtr(250000, 1.5) = %v, want 375000", got)
	}
	zero := ptcalc.DiscountPtr(int64Ptr(1_000_000), 0)
	if zero == nil || *zero != 0 {
		t.Fatalf("DiscountPtr(1000000, 0) = %v, want pointer to 0", zero)
	}
}

func TestDiscountPrices_AllComponents(t *testing.T) {
	t.Parallel()
	in := ptcalc.UnitPrices{
		Input:      1_000_000,
		Output:     2_000_000,
		CacheRead:  int64Ptr(250_000),
		CacheWrite: int64Ptr(1_250_000),
		Reasoning:  nil,
	}
	got := ptcalc.DiscountPrices(in, 1_500_000)
	if got.Input != 1_500_000 || got.Output != 3_000_000 {
		t.Fatalf("input/output = %d/%d, want 1500000/3000000", got.Input, got.Output)
	}
	if got.CacheRead == nil || *got.CacheRead != 375_000 {
		t.Fatalf("cache read = %v, want 375000", got.CacheRead)
	}
	if got.CacheWrite == nil || *got.CacheWrite != 1_875_000 {
		t.Fatalf("cache write = %v, want 1875000", got.CacheWrite)
	}
	if got.Reasoning != nil {
		t.Fatalf("reasoning = %v, want nil", *got.Reasoning)
	}

	nonBudget := ptcalc.DiscountPrices(in, 0)
	if nonBudget.Input != 0 || nonBudget.Output != 0 {
		t.Fatalf("non-budget input/output = %d/%d, want 0/0", nonBudget.Input, nonBudget.Output)
	}
	if nonBudget.CacheRead == nil || *nonBudget.CacheRead != 0 {
		t.Fatalf("non-budget cache read = %v, want pointer to 0", nonBudget.CacheRead)
	}
	if nonBudget.CacheWrite == nil || *nonBudget.CacheWrite != 0 {
		t.Fatalf("non-budget cache write = %v, want pointer to 0", nonBudget.CacheWrite)
	}
	if nonBudget.Reasoning != nil {
		t.Fatalf("non-budget reasoning = %v, want nil", nonBudget.Reasoning)
	}
}

func TestDefaultMultiplierMicro(t *testing.T) {
	t.Parallel()
	if ptcalc.DefaultMultiplierMicro != 1_000_000 {
		t.Fatalf("DefaultMultiplierMicro = %d, want 1000000", ptcalc.DefaultMultiplierMicro)
	}
}

// T-PQ-10: overflow-safe integer arithmetic (no wraparound to a negative
// value); results saturate at math.MaxInt64.
func TestDiscount_OverflowSafe(t *testing.T) {
	t.Parallel()
	if got := ptcalc.Discount(math.MaxInt64, ptcalc.DefaultMultiplierMicro); got != math.MaxInt64 {
		t.Fatalf("Discount(MaxInt64, 1.0) = %d, want MaxInt64", got)
	}
	if got := ptcalc.Discount(math.MaxInt64, math.MaxInt64); got != math.MaxInt64 {
		t.Fatalf("Discount(MaxInt64, MaxInt64) = %d, want saturated MaxInt64", got)
	}
	if got := ptcalc.Discount(math.MaxInt64/2, 2_000_000); got != math.MaxInt64 {
		t.Fatalf("Discount(MaxInt64/2, 2.0) = %d, want saturated MaxInt64", got)
	}
	// Large but in-range values stay exact.
	if got := ptcalc.Discount(1_000_000_000, 1_000_000_000); got != 1_000_000_000_000 {
		t.Fatalf("Discount(1e9, 1e9) = %d, want 1000000000000", got)
	}
	if got := ptcalc.Discount(math.MaxInt64, 1); got != 9_223_372_036_855 { // floor((MaxInt64 + 500000)/1e6)
		t.Fatalf("Discount(MaxInt64, 1 micro) = %d, want 9223372036855", got)
	}
}
