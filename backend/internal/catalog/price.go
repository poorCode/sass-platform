package catalog

import "sort"

// LinkPriceIntervals sorts prices by EffectiveFrom ascending and sets each
// version's EffectiveTo to the next version's EffectiveFrom; the last version
// stays open-ended (EffectiveTo = nil). The resulting half-open intervals
// [effective_from, effective_to) are contiguous and never overlap
// (docs/data/model-catalog.md §2, T-CAT-02).
//
// Used when appending a price version in the ops API. The input slice is not
// modified.
func LinkPriceIntervals(prices []Price) []Price {
	out := make([]Price, len(prices))
	copy(out, prices)
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].EffectiveFrom.Before(out[j].EffectiveFrom)
	})
	for i := range out {
		out[i].EffectiveTo = nil
	}
	for i := 0; i+1 < len(out); i++ {
		next := out[i+1].EffectiveFrom
		out[i].EffectiveTo = &next
	}
	return out
}
