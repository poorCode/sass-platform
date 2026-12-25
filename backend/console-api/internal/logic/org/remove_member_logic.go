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

type RemoveMemberLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewRemoveMemberLogic(ctx context.Context, svcCtx *svc.ServiceContext) *RemoveMemberLogic {
	return &RemoveMemberLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// RemoveMember removes a member from the current org; requires the caller's
// password; the last active Owner is rejected with 409 last_owner.
func (l *RemoveMemberLogic) RemoveMember(req *types.MemberIDReq) (resp *types.StatusResp, err error) {
	info := httpmw.ClientInfoFromContext(l.ctx)
	if err := l.svcCtx.Org.RemoveMember(l.ctx, sessionauth.SessionFromContext(l.ctx), org.RemoveMemberInput{
		MemberID: req.ID, Password: req.Password, IP: info.IP, UserAgent: info.UserAgent,
	}); err != nil {
		return nil, err
	}
	return &types.StatusResp{Status: "ok"}, nil
}
