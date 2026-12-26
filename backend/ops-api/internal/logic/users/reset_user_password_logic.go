// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package users

import (
	"context"

	"github.com/poorCode/sass-platform/backend/ops-api/internal/logic"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type ResetUserPasswordLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewResetUserPasswordLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ResetUserPasswordLogic {
	return &ResetUserPasswordLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// ResetUserPassword generates a one-time password reset token (1h), revokes
// all tenant sessions and returns the reset link + token once.
func (l *ResetUserPasswordLogic) ResetUserPassword(req *types.UserIDReq) (resp *types.ResetPasswordResp, err error) {
	actor, err := logic.ActorFromContext(l.ctx)
	if err != nil {
		return nil, err
	}
	out, err := l.svcCtx.Ops.ResetUserPassword(l.ctx, actor, req.ID)
	if err != nil {
		return nil, err
	}
	return &types.ResetPasswordResp{ResetLink: out.ResetLink, Token: out.Token}, nil
}
