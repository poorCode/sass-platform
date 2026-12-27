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

type PatchModelLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewPatchModelLogic(ctx context.Context, svcCtx *svc.ServiceContext) *PatchModelLogic {
	return &PatchModelLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// PatchModel edits a model under optimistic locking; model_name is immutable.
func (l *PatchModelLogic) PatchModel(req *types.PatchModelReq) (resp *types.ModelItem, err error) {
	actor, err := logic.ActorFromContext(l.ctx)
	if err != nil {
		return nil, err
	}
	m, err := l.svcCtx.Ops.PatchModel(l.ctx, actor, ops.PatchModelInput{
		ID:                req.ID,
		Provider:          req.Provider,
		RouterModelID:     req.RouterModelID,
		Modalities:        req.Modalities,
		ContextWindow:     req.ContextWindow,
		MaxOutputTokens:   req.MaxOutputTokens,
		Version:           req.Version,
		ModelName:         req.ModelName,
		PTMultiplierMicro: req.PTMultiplierMicro,
	})
	if err != nil {
		return nil, err
	}
	item := view.ModelItem(*m)
	return &item, nil
}
