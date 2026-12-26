// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package models

import (
	"context"

	"github.com/poorCode/sass-platform/backend/ops-api/internal/logic/view"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/ops"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type ListModelPricesLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewListModelPricesLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ListModelPricesLogic {
	return &ListModelPricesLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// ListModelPrices lists a model's price versions ascending by effective_from.
func (l *ListModelPricesLogic) ListModelPrices(req *types.ListModelPricesReq) (resp *types.ModelPricesResp, err error) {
	page, err := l.svcCtx.Ops.ListModelPrices(l.ctx, ops.ListPricesInput{
		ModelID: req.ID, Limit: req.Limit, Cursor: req.Cursor,
	})
	if err != nil {
		return nil, err
	}
	items := make([]types.ModelPriceItem, len(page.Items))
	for i, p := range page.Items {
		items[i] = view.PriceItem(p)
	}
	return &types.ModelPricesResp{Items: items, NextCursor: page.NextCursor}, nil
}
