// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package models

import (
	"context"

	"github.com/poorCode/sass-platform/backend/ops-api/internal/logic/view"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type GetModelLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewGetModelLogic(ctx context.Context, svcCtx *svc.ServiceContext) *GetModelLogic {
	return &GetModelLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// GetModel returns a model with all price versions ascending.
func (l *GetModelLogic) GetModel(req *types.ModelIDReq) (resp *types.ModelItem, err error) {
	m, err := l.svcCtx.Ops.GetModel(l.ctx, req.ID)
	if err != nil {
		return nil, err
	}
	item := view.ModelItem(*m)
	return &item, nil
}
