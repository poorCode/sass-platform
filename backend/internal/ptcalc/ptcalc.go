// Package ptcalc implements the shared pt discount calculation
// (docs/adr/0023-personal-quota-and-pt-budget-as-first-class-concepts.md,
// GLOSSARY.md pt / pt 倍率): integer micro-units with half-up rounding and
// overflow-safe arithmetic. It is the single pure rule reused by the console
// catalog read path (discounted unit prices) and by internal/ptcost, the
// per-request pt cost module (reservation, actual pt and the usage_costs
// ledger snapshot).
package ptcalc

import (
	"math"
	"math/bits"
)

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

// UsagePrices is the subset of a ModelPrice version needed to cost a
// UsageEvent (per 1M tokens, integer micro-units; docs/data/metering-model.md
// §6). CacheRead is nil when the price version does not configure it.
type UsagePrices struct {
	Input     int64
	Output    int64
	CacheRead *int64
}

// ListCostMicro returns the USD list cost of one usage event in integer
// micro-units:
//
//	component(input_tokens, input_price)
//	+ component(output_tokens, output_price)
//	+ component(cache_read_tokens, cache_read_price)   (0 when nil)
//
// Each component is tokens × price / 1_000_000 rounded half up (integer
// arithmetic, saturating at math.MaxInt64 on overflow). It is the single
// rounding rule used by the usage_events cost helper and the usage_costs pt
// ledger (T-PQ-10).
func ListCostMicro(p UsagePrices, inputTokens, outputTokens, cacheReadTokens int64) int64 {
	total := component(inputTokens, p.Input)
	total = satAdd(total, component(outputTokens, p.Output))
	if p.CacheRead != nil {
		total = satAdd(total, component(cacheReadTokens, *p.CacheRead))
	}
	return total
}

// EventPT returns the list cost (USD micro-units) and the pt cost (pt
// micro-units) of one usage event:
//
//	list_cost_micro = ListCostMicro(prices, tokens...)
//	pt_micro        = Discount(list_cost_micro, multiplier)
//
// A zero multiplier (不扣预算模型) yields 0 pt while the list cost is still
// reported. Both values saturate at math.MaxInt64 instead of wrapping.
func EventPT(p UsagePrices, inputTokens, outputTokens, cacheReadTokens, multiplier int64) (listMicro, ptMicro int64) {
	listMicro = ListCostMicro(p, inputTokens, outputTokens, cacheReadTokens)
	ptMicro = Discount(listMicro, multiplier)
	return listMicro, ptMicro
}

// ReservePT returns the personal quota reservation in pt micro-units for one
// request (ADR-0023, docs/data/quota-and-rate-limit.md §3):
//
//	reserved_pt_micro = EventPT(prices, inputEstimate, reserveOutput, 0, multiplier).pt
//
// where reserveOutput = min(maxCompletionTokens, modelMaxOutputTokens) and an
// unspecified/non-positive maxCompletionTokens uses the model max output (the
// same TPM/monthly reservation split, estimator.Reserve). It shares the ledger
// rounding rule (per-component half-up, then multiplier half-up): a zero
// multiplier (不扣预算模型), zero prices (no current price version) and
// non-positive input estimate all yield 0 pt; results saturate at MaxInt64.
func ReservePT(prices UsagePrices, inputEstimate, maxCompletionTokens, modelMaxOutputTokens, multiplier int64) int64 {
	input := inputEstimate
	if input < 0 {
		input = 0
	}
	output := ReserveOutputTokens(maxCompletionTokens, modelMaxOutputTokens)
	_, pt := EventPT(prices, input, output, 0, multiplier)
	return pt
}

// ReserveOutputTokens returns min(maxCompletionTokens, modelMaxOutputTokens):
// non-positive maxCompletionTokens means unspecified and uses the model
// output limit; negative limits clamp to zero (embeddings have no output).
func ReserveOutputTokens(maxCompletionTokens, modelMaxOutputTokens int64) int64 {
	output := maxCompletionTokens
	if output <= 0 {
		output = modelMaxOutputTokens
	}
	if modelMaxOutputTokens < output {
		output = modelMaxOutputTokens
	}
	if output < 0 {
		output = 0
	}
	return output
}

// component computes tokens/1e6 × price, rounded half up, with saturation at
// math.MaxInt64 (no int64 wraparound for huge token counts or prices).
func component(tokens, price int64) int64 {
	if tokens <= 0 || price <= 0 {
		return 0
	}
	millions := tokens / 1_000_000
	rem := tokens % 1_000_000
	total := satMul(millions, price)
	if rem == 0 {
		return total
	}
	// rem < 1e6; rem*price may still overflow int64 for huge prices, so
	// compute the 128-bit product and divide by 1e6 with half-up rounding.
	hi, lo := bits.Mul64(uint64(rem), uint64(price))
	quot, r := bits.Div64(hi, lo, uint64(microUnit))
	// bits.Div64 panics when hi >= microUnit, which cannot happen here because
	// rem < 1e6 and price <= MaxInt64 => rem*price < 1e6 * 2^63 => hi < 2^63.
	if r >= uint64(microUnit/2) {
		if quot == math.MaxUint64 {
			return math.MaxInt64
		}
		quot++
	}
	if quot > math.MaxInt64 {
		return math.MaxInt64
	}
	return satAdd(total, int64(quot))
}

// satMul multiplies two non-negative int64 values, saturating at MaxInt64.
func satMul(a, b int64) int64 {
	if a <= 0 || b <= 0 {
		return 0
	}
	if a > math.MaxInt64/b {
		return math.MaxInt64
	}
	return a * b
}

// satAdd adds two non-negative int64 values, saturating at MaxInt64.
func satAdd(a, b int64) int64 {
	if a > math.MaxInt64-b {
		return math.MaxInt64
	}
	return a + b
}
