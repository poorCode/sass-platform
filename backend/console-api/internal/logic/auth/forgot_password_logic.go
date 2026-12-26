// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package auth

import (
	"context"

	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
	"github.com/poorCode/sass-platform/backend/internal/apperror"

	"github.com/zeromicro/go-zero/core/logx"
)

type ForgotPasswordLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewForgotPasswordLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ForgotPasswordLogic {
	return &ForgotPasswordLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// ForgotPassword is reserved and disabled in v1: self-service password reset
// is not offered (platform ops generate one-time reset links via /ops;
// docs/architecture/console-identity.md §7). It responds 404 not_found so the
// endpoint exists in the contract without enabling a flow.
func (l *ForgotPasswordLogic) ForgotPassword(_ *types.ForgotPasswordReq) (resp *types.StatusResp, err error) {
	return nil, apperror.NotFound()
}
