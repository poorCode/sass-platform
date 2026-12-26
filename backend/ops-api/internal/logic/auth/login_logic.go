// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package auth

import (
	"context"

	"github.com/poorCode/sass-platform/backend/internal/httpmw"
	opsauth "github.com/poorCode/sass-platform/backend/ops-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/types"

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

// Login authenticates an ops admin and returns {user, csrf_token}. The issued
// ops session cookie (__Host-ops_session) is queued on the request's CookieJar
// so the handler writes Set-Cookie after the logic returns.
func (l *LoginLogic) Login(req *types.LoginReq) (resp *types.LoginResp, err error) {
	info := httpmw.ClientInfoFromContext(l.ctx)
	out, err := l.svcCtx.Auth.Login(l.ctx, opsauth.LoginInput{
		Email: req.Email, Password: req.Password, IP: info.IP, UserAgent: info.UserAgent,
	})
	if err != nil {
		return nil, err
	}
	opsauth.CookieJarFromContext(l.ctx).Add(opsauth.SessionCookieFor(out.Session, l.svcCtx.Config.Auth.CookieSecure))
	return &types.LoginResp{
		User:      types.OpsUserItem{ID: out.User.ID, Email: out.User.Email},
		CSRFToken: out.CSRFToken,
	}, nil
}
