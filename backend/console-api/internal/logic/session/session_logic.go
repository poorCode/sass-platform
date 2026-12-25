// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package session

import (
	"context"
	"time"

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
	orgs := make([]types.OrgSummary, len(view.Orgs))
	for i, o := range view.Orgs {
		orgs[i] = types.OrgSummary{ID: o.ID, Name: o.Name, Role: o.Role}
	}
	return &types.SessionResp{
		User:       types.UserItem{ID: view.User.ID, Email: view.User.Email, Status: view.User.Status},
		CurrentOrg: types.OrgItem{ID: view.CurrentOrg.ID, Name: view.CurrentOrg.Name, Status: view.CurrentOrg.Status, CreatedAt: view.CurrentOrg.CreatedAt.UTC().Format(time.RFC3339)},
		Role:       view.Role,
		CSRFToken:  view.CSRFToken,
		Orgs:       orgs,
	}, nil
}
