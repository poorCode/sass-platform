// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package users

import (
	"context"

	"github.com/poorCode/sass-platform/backend/ops-api/internal/logic"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/logic/view"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type DisableUserLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewDisableUserLogic(ctx context.Context, svcCtx *svc.ServiceContext) *DisableUserLogic {
	return &DisableUserLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// DisableUser disables a tenant user and revokes all tenant sessions.
func (l *DisableUserLogic) DisableUser(req *types.UserIDReq) (resp *types.UserItem, err error) {
	actor, err := logic.ActorFromContext(l.ctx)
	if err != nil {
		return nil, err
	}
	u, err := l.svcCtx.Ops.DisableUser(l.ctx, actor, req.ID)
	if err != nil {
		return nil, err
	}
	item := view.UserItem(*u)
	return &item, nil
}
