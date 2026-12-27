// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package models

import (
	"context"

	sessionauth "github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type GetModelSummaryLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewGetModelSummaryLogic(ctx context.Context, svcCtx *svc.ServiceContext) *GetModelSummaryLogic {
	return &GetModelSummaryLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// GetModelSummary returns the callable model counts and the highest / lowest
// current input price for the /models page KPIs (docs/api/console-api.md §2.8).
func (l *GetModelSummaryLogic) GetModelSummary() (resp *types.ModelSummaryResp, err error) {
	sum, err := l.svcCtx.Catalog.Summary(l.ctx, sessionauth.SessionFromContext(l.ctx))
	if err != nil {
		return nil, err
	}
	resp = &types.ModelSummaryResp{
		AvailableCount: sum.AvailableCount,
		NonBudgetCount: sum.NonBudgetCount,
	}
	if sum.MaxInputPrice != nil {
		resp.MaxInputPrice = &types.ModelPriceExtreme{
			ModelName:  sum.MaxInputPrice.ModelName,
			InputPrice: sum.MaxInputPrice.InputPrice,
		}
	}
	if sum.MinInputPrice != nil {
		resp.MinInputPrice = &types.ModelPriceExtreme{
			ModelName:  sum.MinInputPrice.ModelName,
			InputPrice: sum.MinInputPrice.InputPrice,
		}
	}
	return resp, nil
}
