// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package session

import (
	"context"

	sessionauth "github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
	"github.com/poorCode/sass-platform/backend/internal/httpmw"

	"github.com/zeromicro/go-zero/core/logx"
)

type SwitchOrgLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewSwitchOrgLogic(ctx context.Context, svcCtx *svc.ServiceContext) *SwitchOrgLogic {
	return &SwitchOrgLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// SwitchOrg switches the session's current org to an org with an active
// membership (404 otherwise) and writes session.org_switched audit.
func (l *SwitchOrgLogic) SwitchOrg(req *types.SwitchOrgReq) (resp *types.SwitchOrgResp, err error) {
	sess := sessionauth.SessionFromContext(l.ctx)
	info := httpmw.ClientInfoFromContext(l.ctx)
	out, err := l.svcCtx.Auth.SwitchOrg(l.ctx, sess, req.OrgID, info.IP, info.UserAgent)
	if err != nil {
		return nil, err
	}
	return &types.SwitchOrgResp{CurrentOrgID: out.CurrentOrgID, Role: out.Role}, nil
}
