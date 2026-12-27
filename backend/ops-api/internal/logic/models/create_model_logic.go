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

type CreateModelLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewCreateModelLogic(ctx context.Context, svcCtx *svc.ServiceContext) *CreateModelLogic {
	return &CreateModelLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// CreateModel creates a catalog model with status fixed to active.
func (l *CreateModelLogic) CreateModel(req *types.CreateModelReq) (resp *types.ModelItem, err error) {
	actor, err := logic.ActorFromContext(l.ctx)
	if err != nil {
		return nil, err
	}
	m, err := l.svcCtx.Ops.CreateModel(l.ctx, actor, ops.CreateModelInput{
		ModelName:         req.ModelName,
		Provider:          req.Provider,
		RouterModelID:     req.RouterModelID,
		Modalities:        req.Modalities,
		ContextWindow:     req.ContextWindow,
		MaxOutputTokens:   req.MaxOutputTokens,
		PTMultiplierMicro: req.PTMultiplierMicro,
	})
	if err != nil {
		return nil, err
	}
	item := view.ModelItem(*m)
	return &item, nil
}
