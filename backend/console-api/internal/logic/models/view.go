package models

import (
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/catalog"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
)

func modelItemFromView(m *catalog.Model) types.ModelItem {
	item := types.ModelItem{
		ID:                m.ModelName,
		ModelName:         m.ModelName,
		Provider:          m.Provider,
		Modalities:        m.Modalities,
		ContextWindow:     m.ContextWindow,
		MaxOutputTokens:   m.MaxOutputTokens,
		Status:            m.Status,
		PTMultiplierMicro: m.PTMultiplierMicro,
		BillingUnit:       catalog.BillingUnit,
		Created:           m.CreatedAt.Unix(),
	}
	if item.Modalities == nil {
		item.Modalities = []string{}
	}
	if m.DeprecatedAt != nil {
		s := m.DeprecatedAt.UTC().Format(time.RFC3339)
		item.DeprecatedAt = &s
	}
	if m.Price != nil {
		p := types.ModelPriceItem{
			InputPrice:    m.Price.InputPrice,
			OutputPrice:   m.Price.OutputPrice,
			EffectiveFrom: m.Price.EffectiveFrom.UTC().Format(time.RFC3339),
		}
		if m.Price.CacheReadPrice != nil {
			v := *m.Price.CacheReadPrice
			p.CacheReadPrice = &v
		}
		if m.Price.CacheWritePrice != nil {
			v := *m.Price.CacheWritePrice
			p.CacheWritePrice = &v
		}
		if m.Price.EffectiveTo != nil {
			s := m.Price.EffectiveTo.UTC().Format(time.RFC3339)
			p.EffectiveTo = &s
		}
		item.Price = p
	}
	if m.PTPrices != nil {
		in := m.PTPrices.Input
		out := m.PTPrices.Output
		item.PTInputPrice = &in
		item.PTOutputPrice = &out
		if m.PTPrices.CacheRead != nil {
			v := *m.PTPrices.CacheRead
			item.PTCacheReadPrice = &v
		}
		if m.PTPrices.CacheWrite != nil {
			v := *m.PTPrices.CacheWrite
			item.PTCacheWritePrice = &v
		}
	}
	return item
}
