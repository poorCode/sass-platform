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

type LeaveOrgLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewLeaveOrgLogic(ctx context.Context, svcCtx *svc.ServiceContext) *LeaveOrgLogic {
	return &LeaveOrgLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// LeaveOrg leaves the session's current org; the last active Owner is
// rejected with 409 last_owner.
func (l *LeaveOrgLogic) LeaveOrg() (resp *types.StatusResp, err error) {
	info := httpmw.ClientInfoFromContext(l.ctx)
	if err := l.svcCtx.Org.LeaveOrg(l.ctx, sessionauth.SessionFromContext(l.ctx), org.LeaveOrgInput{
		IP: info.IP, UserAgent: info.UserAgent,
	}); err != nil {
		return nil, err
	}
	return &types.StatusResp{Status: "ok"}, nil
}
