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

type ListModelsLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewListModelsLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ListModelsLogic {
	return &ListModelsLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// ListModels returns all-status models with optional status/q filters, cursor
// pagination and each model's currently effective price.
func (l *ListModelsLogic) ListModels(req *types.ModelListQuery) (resp *types.ModelListResp, err error) {
	page, err := l.svcCtx.Ops.ListModels(l.ctx, ops.ListModelsInput{
		Status: req.Status, Q: req.Q, Limit: req.Limit, Cursor: req.Cursor,
	})
	if err != nil {
		return nil, err
	}
	items := make([]types.ModelItem, len(page.Items))
	for i, m := range page.Items {
		items[i] = view.ModelItem(m)
	}
	return &types.ModelListResp{Items: items, NextCursor: page.NextCursor}, nil
}
