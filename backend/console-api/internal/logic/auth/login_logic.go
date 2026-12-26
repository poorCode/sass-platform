// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package auth

import (
	"context"

	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
	"github.com/poorCode/sass-platform/backend/internal/httpmw"

	"github.com/zeromicro/go-zero/core/logx"
)

type LoginLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewLoginLogic(ctx context.Context, svcCtx *svc.ServiceContext) *LoginLogic {
	return &LoginLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// Login delegates to the auth service and returns the response body. The
// issued session cookie is queued on the request's CookieJar so the handler
// writes Set-Cookie after the logic returns.
func (l *LoginLogic) Login(req *types.LoginReq) (resp *types.LoginResp, err error) {
	info := httpmw.ClientInfoFromContext(l.ctx)
	out, err := l.svcCtx.Auth.Login(l.ctx, auth.LoginInput{
		Email: req.Email, Password: req.Password, IP: info.IP, UserAgent: info.UserAgent,
	})
	if err != nil {
		return nil, err
	}
	auth.CookieJarFromContext(l.ctx).Add(auth.SessionCookieFor(out.Session, l.svcCtx.Config.Auth.CookieSecure))
	orgs := make([]types.OrgSummary, len(out.Orgs))
	for i, o := range out.Orgs {
		orgs[i] = types.OrgSummary{ID: o.ID, Name: o.Name, Role: o.Role}
	}
	return &types.LoginResp{
		User:         types.UserItem{ID: out.User.ID, Email: out.User.Email, Status: out.User.Status},
		Orgs:         orgs,
		CurrentOrgID: out.CurrentOrgID,
		CSRFToken:    out.CSRFToken,
	}, nil
}
