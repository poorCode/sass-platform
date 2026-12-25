// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package auth

import (
	"context"

	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type ValidateResetTokenLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewValidateResetTokenLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ValidateResetTokenLogic {
	return &ValidateResetTokenLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// ValidateResetToken reports whether a one-time password reset token is usable
// (exists, unused, unexpired). Invalid, expired and used tokens all report
// valid=false so the response never distinguishes them
// (docs/architecture/ops-console.md §4.4).
func (l *ValidateResetTokenLogic) ValidateResetToken(req *types.ResetTokenReq) (resp *types.ResetTokenResp, err error) {
	ok, err := l.svcCtx.Auth.ValidateResetToken(l.ctx, req.Token)
	if err != nil {
		return nil, err
	}
	return &types.ResetTokenResp{Valid: ok}, nil
}
