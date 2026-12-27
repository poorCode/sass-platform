// Package view maps ops domain values to the goctl-generated response types
// shared by the ops-api logic packages.
package view

import (
	"time"

	"github.com/poorCode/sass-platform/backend/ops-api/internal/ops"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/types"
)

func formatTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func formatTimePtr(t *time.Time) *string {
	if t == nil {
		return nil
	}
	v := formatTime(*t)
	return &v
}

// PriceItem maps one price version.
func PriceItem(p ops.Price) types.ModelPriceItem {
	return types.ModelPriceItem{
		ID:              p.ID,
		InputPrice:      p.InputPrice,
		OutputPrice:     p.OutputPrice,
		CacheReadPrice:  p.CacheReadPrice,
		CacheWritePrice: p.CacheWritePrice,
		ReasoningPrice:  p.ReasoningPrice,
		EffectiveFrom:   formatTime(p.EffectiveFrom),
		EffectiveTo:     formatTimePtr(p.EffectiveTo),
	}
}

// ModelItem maps one model (list: CurrentPrice only; detail: Prices included).
func ModelItem(m ops.Model) types.ModelItem {
	modalities := m.Modalities
	if modalities == nil {
		modalities = []string{}
	}
	item := types.ModelItem{
		ID:                m.ID,
		ModelName:         m.ModelName,
		Provider:          m.Provider,
		RouterModelID:     m.RouterModelID,
		Modalities:        modalities,
		ContextWindow:     m.ContextWindow,
		MaxOutputTokens:   m.MaxOutputTokens,
		Status:            m.Status,
		DeprecatedAt:      formatTimePtr(m.DeprecatedAt),
		PTMultiplierMicro: m.PTMultiplierMicro,
		Version:           m.Version,
		CreatedAt:         formatTime(m.CreatedAt),
		UpdatedAt:         formatTime(m.UpdatedAt),
	}
	if m.CurrentPrice != nil {
		p := PriceItem(*m.CurrentPrice)
		item.CurrentPrice = &p
	}
	if m.Prices != nil {
		item.Prices = make([]types.ModelPriceItem, len(m.Prices))
		for i, p := range m.Prices {
			item.Prices[i] = PriceItem(p)
		}
	}
	return item
}

// OrgItem maps one Organization.
func OrgItem(o ops.Org) types.OrgItem {
	return types.OrgItem{
		ID:           o.ID,
		Name:         o.Name,
		Status:       o.Status,
		CreatedAt:    formatTime(o.CreatedAt),
		MemberCount:  o.MemberCount,
		ProjectCount: o.ProjectCount,
	}
}

// OrgProjectItem maps one project row under GET /orgs/:id/projects.
func OrgProjectItem(p ops.OrgProject) types.OrgProjectItem {
	return types.OrgProjectItem{
		ID:        p.ID,
		Name:      p.Name,
		Status:    p.Status,
		CreatedAt: formatTime(p.CreatedAt),
	}
}

// QuotaResp maps the effective project quota and 30d peaks.
func QuotaResp(q ops.Quota) types.QuotaResp {
	return types.QuotaResp{
		RPM:               q.RPM,
		TPM:               q.TPM,
		Concurrency:       q.Concurrency,
		MonthlyTokenQuota: q.MonthlyTokenQuota,
		ProjectVersion:    q.ProjectVersion,
		PeakRequests30d:   q.PeakRequests30d,
		PeakTokens30d:     q.PeakTokens30d,
	}
}

// UserItem maps a tenant User search result.
func UserItem(u ops.User) types.UserItem {
	orgs := make([]types.OpsOrgSummary, len(u.Orgs))
	for i, o := range u.Orgs {
		orgs[i] = types.OpsOrgSummary{OrgID: o.OrgID, OrgName: o.OrgName, Role: o.Role, Status: o.Status}
	}
	return types.UserItem{
		UserID:      u.UserID,
		Email:       u.Email,
		Status:      u.Status,
		LastLoginAt: formatTimePtr(u.LastLoginAt),
		Orgs:        orgs,
	}
}
