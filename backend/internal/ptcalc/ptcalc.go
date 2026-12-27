// Package ptcalc implements the shared pt discount calculation
// (docs/adr/0023-personal-quota-and-pt-budget-as-first-class-concepts.md,
// GLOSSARY.md pt / pt 倍率): integer micro-units with half-up rounding and
// overflow-safe arithmetic. It is the single pure rule reused by the console
// catalog read path (discounted unit prices), the usage consumer (pt cost of
// a usage event) and the gateway (personal quota reservation).
package ptcalc

import "math"

// DefaultMultiplierMicro is the canonical pt multiplier of a model priced at
// list price: 1.000000 in micro-units (1_000_000 = 1.0).
const DefaultMultiplierMicro int64 = 1_000_000

// microUnit is the scale of a pt / multiplier value: 1 pt = 1 USD = 1_000_000
// micro-units (pt_micro), and a multiplier is stored in the same 1e-6 scale.
const microUnit int64 = 1_000_000

// Discount applies a pt multiplier to an integer micro-unit amount:
//
//	(result) = round_half_up(amount × multiplier / 1_000_000)
//
// Negative inputs are treated as zero (prices and multipliers are
// non-negative). A zero multiplier (不扣预算模型) yields zero. A product that
// would overflow int64 saturates at math.MaxInt64 instead of wrapping.
func Discount(amount, multiplier int64) int64 {
	if amount <= 0 || multiplier <= 0 {
		return 0
	}
	if amount > math.MaxInt64/multiplier {
		return math.MaxInt64
	}
	product := amount * multiplier
	quotient := product / microUnit
	remainder := product % microUnit
	if remainder >= microUnit/2 {
		quotient++
	}
	return quotient
}

// DiscountPtr applies Discount to an optional amount: nil stays nil (a price
// component that is not configured remains absent) and a present value keeps
// a non-nil pointer (including pointer to 0 for a non-budget model).
func DiscountPtr(amount *int64, multiplier int64) *int64 {
	if amount == nil {
		return nil
	}
	v := Discount(*amount, multiplier)
	return &v
}

// UnitPrices is a model price version's per-1M-token unit prices in integer
// micro-units (docs/data/model-catalog.md §2). Optional components are nil
// when not configured.
type UnitPrices struct {
	Input      int64
	Output     int64
	CacheRead  *int64
	CacheWrite *int64
	Reasoning  *int64
}

// DiscountPrices applies a pt multiplier to every configured price component
// of a price version; nil optional components stay nil.
func DiscountPrices(in UnitPrices, multiplier int64) UnitPrices {
	return UnitPrices{
		Input:      Discount(in.Input, multiplier),
		Output:     Discount(in.Output, multiplier),
		CacheRead:  DiscountPtr(in.CacheRead, multiplier),
		CacheWrite: DiscountPtr(in.CacheWrite, multiplier),
		Reasoning:  DiscountPtr(in.Reasoning, multiplier),
	}
}
