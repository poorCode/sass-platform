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

// ResendInvitation rotates the token of a pending invitation (max 3 resends)
// and returns the new one-time token and link.
func (l *ResendInvitationLogic) ResendInvitation(req *types.InvitationIDReq) (resp *types.InvitationCreatedResp, err error) {
	info := httpmw.ClientInfoFromContext(l.ctx)
	out, err := l.svcCtx.Org.ResendInvitation(l.ctx, sessionauth.SessionFromContext(l.ctx), org.ResendInvitationInput{
		InvitationID: req.ID, IP: info.IP, UserAgent: info.UserAgent,
	})
	if err != nil {
		return nil, err
	}
	return invitationCreatedFromView(out), nil
}
