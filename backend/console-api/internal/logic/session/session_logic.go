// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package session

import (
	"context"

	sessionauth "github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type SessionLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewSessionLogic(ctx context.Context, svcCtx *svc.ServiceContext) *SessionLogic {
	return &SessionLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// Session returns the current user, current org, role, CSRF token and the
// user's org list (the session is loaded by AuthMiddleware into ctx).
func (l *SessionLogic) Session() (resp *types.SessionResp, err error) {
	sess := sessionauth.SessionFromContext(l.ctx)
	view, err := l.svcCtx.Auth.SessionView(l.ctx, sess)
	if err != nil {
		return nil, err
	}
	cur := &sessionauth.Session{
		UserID: view.User.ID, Email: view.User.Email, UserStatus: view.User.Status,
		CurrentOrgID: view.CurrentOrg.ID, OrgName: view.CurrentOrg.Name, OrgStatus: view.CurrentOrg.Status,
		OrgCreatedAt: view.CurrentOrg.CreatedAt, Role: view.Role,
	}
	return sessionRespFromView(cur, view.CSRFToken, view.Orgs), nil
}
