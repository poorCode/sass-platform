// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package org

import (
	"context"

	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type ResendInvitationLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewResendInvitationLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ResendInvitationLogic {
	return &ResendInvitationLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *ResendInvitationLogic) ResendInvitation(req *types.InvitationIDReq) (resp *types.InvitationCreatedResp, err error) {
	// todo: add your logic here and delete this line

	return
}
