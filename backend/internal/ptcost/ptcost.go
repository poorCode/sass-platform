// Package ptcost is the per-request pt cost module
// (docs/adr/0023-personal-quota-and-pt-budget-as-first-class-concepts.md,
// docs/adr/0024-personal-quota-config-cache-and-event-multiplier-snapshot.md,
// GLOSSARY.md pt / pt 倍率, docs/data/metering-model.md §6,
// docs/data/quota-and-rate-limit.md §3).
//
// It turns one Model's request-start cost snapshot — the price version
// effective at the request time and the pt 倍率 — plus token counts into
// every pt quantity the platform records:
//
//   - the Personal Quota reservation (Snapshot.ReservePT),
//   - the actual pt used when the request ends (Snapshot.ActualPT),
//   - the usage_costs ledger snapshot of a UsageEvent (Snapshot.Ledger).
//
// The same Snapshot feeds all three, so the gateway's reservation, its
// release correction and the consumer's ledger row of one request can never
// disagree on the price or the multiplier (ADR-0023, ADR-0024). A zero
// multiplier (不扣预算模型) yields 0 pt everywhere. The pure rounding rule
// (integer micro-units, half-up, overflow saturating) stays in
// internal/ptcalc.
package ptcost

import "github.com/poorCode/sass-platform/backend/internal/ptcalc"

// Price is one ModelPrice version's per-1M-token prices in integer
// micro-units (docs/data/model-catalog.md §2). CacheReadPrice is nil when the
// version does not configure it.
type Price struct {
	InputPrice     int64
	OutputPrice    int64
	CacheReadPrice *int64
}

// Snapshot is the request-start cost snapshot of one Model: the price version
// (nil when no price covers the request time) and the pt 倍率 in micro-units.
type Snapshot struct {
	Price           *Price
	MultiplierMicro int64
}

// UsesPersonalQuota reports whether the model's calls consume personal budget:
// false for a 不扣预算模型 (pt 倍率 = 0), which skips the Personal Quota
// dimension entirely (ADR-0023). A model without a current price version is
// still checked (its reservation is 0).
func (s Snapshot) UsesPersonalQuota() bool {
	return s.MultiplierMicro > 0
}

// ReservePT returns the Personal Quota reservation in pt micro-units for one
// request: the pt of the input estimate plus
// min(maxCompletionTokens, modelMaxOutputTokens) output tokens at this
// snapshot's price and multiplier (ADR-0023). It is 0 for a 不扣预算模型, a
// snapshot without a price version, and non-positive estimates.
func (s Snapshot) ReservePT(inputEstimate, maxCompletionTokens, modelMaxOutputTokens int64) int64 {
	return ptcalc.ReservePT(s.usagePrices(), inputEstimate, maxCompletionTokens, modelMaxOutputTokens, s.MultiplierMicro)
}

// ActualPT returns the actual pt cost in pt micro-units of one metered call
// with the given token counts, at this snapshot's price and multiplier.
// It is 0 for a 不扣预算模型 and a snapshot without a price version.
func (s Snapshot) ActualPT(inputTokens, outputTokens, cacheReadTokens int64) int64 {
	_, pt := ptcalc.EventPT(s.usagePrices(), inputTokens, outputTokens, cacheReadTokens, s.MultiplierMicro)
	return pt
}

// Ledger returns the list cost (USD micro-units) and the pt cost (pt
// micro-units) snapshotted into usage_costs for one UsageEvent:
//
//	list_cost_micro = ListCostMicro(price, tokens)
//	pt_micro        = Discount(list_cost_micro, multiplier)
//
// A zero multiplier (不扣预算模型) yields 0 pt while the list cost is still
// reported; a snapshot without a price version yields 0/0.
func (s Snapshot) Ledger(inputTokens, outputTokens, cacheReadTokens int64) (listMicro, ptMicro int64) {
	return ptcalc.EventPT(s.usagePrices(), inputTokens, outputTokens, cacheReadTokens, s.MultiplierMicro)
}

// MultiplierSnapshot returns the request-start pt 倍率 as the pointer carried
// on UsageEvent.PTMultiplierMicro (ADR-0024): the consumer's ledger row uses
// this multiplier even for delayed or replayed events.
func (s Snapshot) MultiplierSnapshot() *int64 {
	m := s.MultiplierMicro
	return &m
}

func (s Snapshot) usagePrices() ptcalc.UsagePrices {
	if s.Price == nil {
		return ptcalc.UsagePrices{}
	}
	return ptcalc.UsagePrices{Input: s.Price.InputPrice, Output: s.Price.OutputPrice, CacheRead: s.Price.CacheReadPrice}
}
