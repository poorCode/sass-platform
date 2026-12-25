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

type SetModelStatusLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewSetModelStatusLogic(ctx context.Context, svcCtx *svc.ServiceContext) *SetModelStatusLogic {
	return &SetModelStatusLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// SetModelStatus applies the model lifecycle state machine under optimistic
// locking.
func (l *SetModelStatusLogic) SetModelStatus(req *types.ModelStatusReq) (resp *types.ModelItem, err error) {
	actor, err := logic.ActorFromContext(l.ctx)
	if err != nil {
		return nil, err
	}
	m, err := l.svcCtx.Ops.SetModelStatus(l.ctx, actor, ops.SetStatusInput{
		ID: req.ID, Status: req.Status, Version: req.Version,
	})
	if err != nil {
		return nil, err
	}
	item := view.ModelItem(*m)
	return &item, nil
}
