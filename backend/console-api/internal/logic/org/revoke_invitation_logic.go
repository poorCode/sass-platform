// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package org

import (
	"context"

	sessionauth "github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/org"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
	"github.com/poorCode/sass-platform/backend/internal/httpmw"

	"github.com/zeromicro/go-zero/core/logx"
)

type RevokeInvitationLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewRevokeInvitationLogic(ctx context.Context, svcCtx *svc.ServiceContext) *RevokeInvitationLogic {
	return &RevokeInvitationLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// RevokeInvitation revokes a pending invitation.
func (l *RevokeInvitationLogic) RevokeInvitation(req *types.InvitationIDReq) (resp *types.StatusResp, err error) {
	info := httpmw.ClientInfoFromContext(l.ctx)
	if err := l.svcCtx.Org.RevokeInvitation(l.ctx, sessionauth.SessionFromContext(l.ctx), org.RevokeInvitationInput{
		InvitationID: req.ID, IP: info.IP, UserAgent: info.UserAgent,
	}); err != nil {
		return nil, err
	}
	return &types.StatusResp{Status: "ok"}, nil
}
