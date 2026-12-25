// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package session

import (
	"context"

	"github.com/poorCode/sass-platform/backend/internal/apperror"
	opsauth "github.com/poorCode/sass-platform/backend/ops-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type LogoutLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewLogoutLogic(ctx context.Context, svcCtx *svc.ServiceContext) *LogoutLogic {
	return &LogoutLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// Logout revokes the current ops session and queues a cookie clear for the
// handler to write.
func (l *LogoutLogic) Logout() (resp *types.StatusResp, err error) {
	sess := opsauth.SessionFromContext(l.ctx)
	if sess == nil {
		return nil, apperror.Unauthenticated()
	}
	if err := l.svcCtx.Auth.Logout(l.ctx, opsauth.RawSessionCookieFromContext(l.ctx), sess); err != nil {
		return nil, err
	}
	opsauth.CookieJarFromContext(l.ctx).Add(opsauth.ClearSessionCookie(l.svcCtx.Config.Auth.CookieSecure))
	return &types.StatusResp{Status: "ok"}, nil
}
