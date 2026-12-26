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

type ChangePasswordLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewChangePasswordLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ChangePasswordLogic {
	return &ChangePasswordLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// ChangePassword verifies the current password, revokes all sessions of the
// user and re-logs the current session in the same org (new cookie queued).
func (l *ChangePasswordLogic) ChangePassword(req *types.ChangePasswordReq) (resp *types.StatusResp, err error) {
	info := httpmw.ClientInfoFromContext(l.ctx)
	st, err := l.svcCtx.Auth.ChangePassword(l.ctx, sessionauth.RawSessionCookieFromContext(l.ctx), sessionauth.ChangePasswordInput{
		CurrentPassword: req.CurrentPassword, NewPassword: req.NewPassword,
		IP: info.IP, UserAgent: info.UserAgent,
	})
	if err != nil {
		return nil, err
	}
	sessionauth.CookieJarFromContext(l.ctx).Add(sessionauth.SessionCookieFor(st, l.svcCtx.Config.Auth.CookieSecure))
	return &types.StatusResp{Status: "ok"}, nil
}
