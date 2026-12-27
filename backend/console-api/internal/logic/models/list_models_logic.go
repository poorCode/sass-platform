// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package models

import (
	"context"

	sessionauth "github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/catalog"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"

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

// ListModels returns callable models (active + deprecated) with current
// prices, pt multiplier and discounted pt unit prices.
func (l *ListModelsLogic) ListModels(req *types.ModelsQuery) (resp *types.ModelListResp, err error) {
	page, err := l.svcCtx.Catalog.ListModels(l.ctx, sessionauth.SessionFromContext(l.ctx), catalog.ListInput{
		Q: req.Q, Limit: req.Limit, Cursor: req.Cursor, Sort: req.Sort, Budget: req.Budget,
	})
	if err != nil {
		return nil, err
	}
	items := make([]types.ModelItem, len(page.Items))
	for i := range page.Items {
		items[i] = modelItemFromView(&page.Items[i])
	}
	return &types.ModelListResp{Items: items, NextCursor: page.NextCursor}, nil
}
