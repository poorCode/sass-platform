package personal

import (
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/personalkeys"
	"github.com/poorCode/sass-platform/backend/console-api/internal/personalquota"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
	usagesvc "github.com/poorCode/sass-platform/backend/console-api/internal/usage"
)

func keyItemFromView(k *personalkeys.Key) types.PersonalAPIKeyItem {
	item := types.PersonalAPIKeyItem{
		KeyID:       k.KeyID,
		Last4:       k.Last4,
		Masked:      k.Masked,
		Status:      k.Status,
		CreatedAt:   k.CreatedAt.UTC().Format(time.RFC3339),
		ProjectID:   k.ProjectID,
		ProjectName: k.ProjectName,
	}
	if k.LastUsedAt != nil {
		s := k.LastUsedAt.UTC().Format(time.RFC3339)
		item.LastUsedAt = &s
	}
	if k.ExpiresAt != nil {
		s := k.ExpiresAt.UTC().Format(time.RFC3339)
		item.ExpiresAt = &s
	}
	return item
}

func keyResp(view *personalkeys.View) *types.PersonalAPIKeyResp {
	resp := &types.PersonalAPIKeyResp{HasActiveProject: view.HasActiveProject}
	if view.Key != nil {
		item := keyItemFromView(view.Key)
		resp.Key = &item
	}
	return resp
}

func keySecretResp(out *personalkeys.CreateOutput) *types.PersonalAPIKeySecretResp {
	return &types.PersonalAPIKeySecretResp{Key: keyItemFromView(&out.Key), Secret: out.Secret}
}

// personalUsageResp maps the GET /personal/usage service result to the wire
// response (RFC 3339 UTC timestamps, JSON-safe slices).
func personalUsageResp(res *usagesvc.PersonalUsageResult) *types.PersonalUsageResp {
	buckets := make([]types.PersonalUsageBucket, len(res.Buckets))
	for i := range res.Buckets {
		b := &res.Buckets[i]
		models := make([]types.PersonalUsageModelSlice, len(b.Models))
		for j := range b.Models {
			m := &b.Models[j]
			models[j] = types.PersonalUsageModelSlice{
				ModelID:     m.ModelID,
				ModelName:   m.ModelName,
				Requests:    m.Requests,
				TotalTokens: m.TotalTokens,
				PTMicro:     m.PTMicro,
			}
		}
		buckets[i] = types.PersonalUsageBucket{
			BucketStart: b.BucketStart.UTC().Format(time.RFC3339),
			Requests:    b.Requests,
			TotalTokens: b.TotalTokens,
			PTMicro:     b.PTMicro,
			Models:      models,
		}
	}
	byModel := make([]types.PersonalUsageModelRow, len(res.ByModel))
	for i := range res.ByModel {
		m := &res.ByModel[i]
		byModel[i] = types.PersonalUsageModelRow{
			ModelID:         m.ModelID,
			ModelName:       m.ModelName,
			Requests:        m.Requests,
			InputTokens:     m.InputTokens,
			CacheReadTokens: m.CacheReadTokens,
			TotalTokens:     m.TotalTokens,
			CacheHitRate:    m.CacheHitRate,
			PTMicro:         m.PTMicro,
			Share:           m.Share,
		}
	}
	return &types.PersonalUsageResp{
		Granularity: res.Granularity,
		From:        res.From.UTC().Format(time.RFC3339),
		To:          res.To.UTC().Format(time.RFC3339),
		Model:       res.Model,
		Totals: types.PersonalUsageTotals{
			Requests:      res.Totals.Requests,
			TotalTokens:   res.Totals.TotalTokens,
			PTMicro:       res.Totals.PTMicro,
			CoveredModels: res.Totals.CoveredModels,
		},
		Buckets: buckets,
		ByModel: byModel,
	}
}

func quotaResp(v *personalquota.View) *types.PersonalQuotaResp {
	return &types.PersonalQuotaResp{
		MonthlyPTMicro:        v.MonthlyPTMicro,
		UsedPTMicro:           v.UsedPTMicro,
		RemainingPTMicro:      v.RemainingPTMicro,
		Source:                v.Source,
		DefaultMonthlyPTMicro: v.DefaultMonthlyPTMicro,
		PeriodStart:           v.PeriodStart.UTC().Format(time.RFC3339),
		PeriodEnd:             v.PeriodEnd.UTC().Format(time.RFC3339),
		ResetAt:               v.PeriodEnd.UTC().Format(time.RFC3339),
		Exhausted:             v.Exhausted,
		Month: types.PersonalQuotaPeriodKPI{
			Requests:      v.Month.Requests,
			TotalTokens:   v.Month.TotalTokens,
			PTMicro:       v.Month.PTMicro,
			CoveredModels: v.Month.CoveredModels,
		},
	}
}
