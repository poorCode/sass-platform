// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package usage

import (
	"context"
	"time"

	sessionauth "github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type GetUsageSummaryLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewGetUsageSummaryLogic(ctx context.Context, svcCtx *svc.ServiceContext) *GetUsageSummaryLogic {
	return &GetUsageSummaryLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// GetUsageSummary returns overview KPIs and the usage series for the range.
func (l *GetUsageSummaryLogic) GetUsageSummary(req *types.UsageSummaryQuery) (resp *types.UsageSummaryResp, err error) {
	sum, err := l.svcCtx.Usage.GetSummary(l.ctx, sessionauth.SessionFromContext(l.ctx), req.Range)
	if err != nil {
		return nil, err
	}
	series := make([]types.UsageSeriesPoint, len(sum.Series))
	for i := range sum.Series {
		series[i] = types.UsageSeriesPoint{
			BucketStart: sum.Series[i].BucketStart.UTC().Format(time.RFC3339),
			Requests:    sum.Series[i].Requests,
			TotalTokens: sum.Series[i].TotalTokens,
			ErrorRate:   sum.Series[i].ErrorRate,
		}
	}
	return &types.UsageSummaryResp{
		Requests:     sum.Requests,
		TotalTokens:  sum.TotalTokens,
		ErrorRate:    sum.ErrorRate,
		AvgLatencyMs: sum.AvgLatencyMs,
		Series:       series,
	}, nil
}
