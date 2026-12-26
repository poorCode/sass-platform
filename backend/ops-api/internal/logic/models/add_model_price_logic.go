// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package models

import (
	"context"

	"github.com/poorCode/sass-platform/backend/ops-api/internal/logic"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/logic/view"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/ops"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type AddModelPriceLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewAddModelPriceLogic(ctx context.Context, svcCtx *svc.ServiceContext) *AddModelPriceLogic {
	return &AddModelPriceLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// AddModelPrice appends a price version and links the adjacent half-open
// intervals in the same transaction.
func (l *AddModelPriceLogic) AddModelPrice(req *types.AddPriceReq) (resp *types.ModelPriceItem, err error) {
	actor, err := logic.ActorFromContext(l.ctx)
	if err != nil {
		return nil, err
	}
	p, err := l.svcCtx.Ops.AddModelPrice(l.ctx, actor, ops.AddPriceInput{
		ModelID:         req.ID,
		InputPrice:      req.InputPrice,
		OutputPrice:     req.OutputPrice,
		CacheReadPrice:  req.CacheReadPrice,
		CacheWritePrice: req.CacheWritePrice,
		ReasoningPrice:  req.ReasoningPrice,
		EffectiveFrom:   req.EffectiveFrom,
	})
	if err != nil {
		return nil, err
	}
	item := view.PriceItem(*p)
	return &item, nil
}
