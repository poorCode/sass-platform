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

// T-PQ-10 (pt cost of a usage event): list cost sums per-component half-up
// micro-units (input/output/cache-read; nil cache read price contributes 0),
// then pt = round_half_up(list_cost × multiplier / 1e6). Multiplier 0
// (non-budget) yields 0 pt while the list cost is still recorded.
func TestEventPT_ListCostAndMultiplier(t *testing.T) {
	t.Parallel()
	p := ptcalc.UsagePrices{Input: 1_000_000, Output: 2_000_000, CacheRead: int64Ptr(500_000)}
	cases := []struct {
		name       string
		prices     ptcalc.UsagePrices
		input      int64
		output     int64
		cacheRead  int64
		multiplier int64
		wantList   int64
		wantPT     int64
	}{
		// 2 tokens in at $1/1M = 2 micro + 1 token out at $2/1M = 2 micro + 0 cache.
		{"default multiplier identity", p, 2, 1, 0, 1_000_000, 4, 4},
		{"half multiplier", p, 2, 1, 0, 500_000, 4, 2},
		{"one and a half multiplier", p, 1_000_000, 0, 0, 1_500_000, 1_000_000, 1_500_000},
		{"non-budget multiplier zero keeps list cost", p, 2, 1, 0, 0, 4, 0},
		// Each component rounds half-up independently before summing:
		// input 1 token @ 500_001 = 0.500001 -> 1; output 1 token @ 500_001 -> 1;
		// total 2, not round(1.000002) = 1.
		{"per-component rounding", ptcalc.UsagePrices{Input: 500_001, Output: 500_001}, 1, 1, 0, 1_000_000, 2, 2},
		// cache_read nil price contributes 0 even with cache tokens.
		{"nil cache read price", ptcalc.UsagePrices{Input: 1_000_000}, 10, 0, 5_000, 1_000_000, 10, 10},
		// cache read priced: 1_000 cache tokens @ $0.50/1M = 500 micro.
		{"cache read priced", p, 0, 0, 1_000, 1_000_000, 500, 500},
		// negative inputs treated as zero.
		{"negative tokens and prices", ptcalc.UsagePrices{Input: -1_000_000}, -5, 0, 0, 1_000_000, 0, 0},
		{"negative multiplier treated as zero", p, 2, 1, 0, -1, 4, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			list, pt := ptcalc.EventPT(tc.prices, tc.input, tc.output, tc.cacheRead, tc.multiplier)
			if list != tc.wantList || pt != tc.wantPT {
				t.Fatalf("EventPT = (list %d, pt %d), want (%d, %d)", list, pt, tc.wantList, tc.wantPT)
			}
		})
	}
}

// T-PQ-10: overflow-safe list cost and pt (saturating at math.MaxInt64).
func TestEventPT_OverflowSafe(t *testing.T) {
	t.Parallel()
	// Huge token count and price: component saturates instead of wrapping.
	prices := ptcalc.UsagePrices{Input: math.MaxInt64, Output: math.MaxInt64}
	list, pt := ptcalc.EventPT(prices, math.MaxInt64, math.MaxInt64, 0, ptcalc.DefaultMultiplierMicro)
	if list != math.MaxInt64 || pt != math.MaxInt64 {
		t.Fatalf("overflow EventPT = (%d, %d), want (%d, %d)", list, pt, int64(math.MaxInt64), int64(math.MaxInt64))
	}
	// Two components each saturating: the sum saturates, not wraps.
	prices2 := ptcalc.UsagePrices{Input: 10_000_000, Output: 10_000_000}
	list, pt = ptcalc.EventPT(prices2, 1_000_000_000_000, 1_000_000_000_000, 0, 1_000_000)
	if list <= 0 || pt <= 0 {
		t.Fatalf("large cost wrapped: list=%d pt=%d", list, pt)
	}
	// Just below saturation stays exact.
	exact := ptcalc.UsagePrices{Input: 1_000_000, Output: 2_000_000, CacheRead: int64Ptr(500_000)}
	list, pt = ptcalc.EventPT(exact, 3_000_000, 1_000_000, 2_000_000, 1_500_000)
	// list = 3 + 2 + 1 = 6 USD; pt = 9 USD.
	if list != 6_000_000 || pt != 9_000_000 {
		t.Fatalf("exact EventPT = (%d, %d), want (6000000, 9000000)", list, pt)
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
