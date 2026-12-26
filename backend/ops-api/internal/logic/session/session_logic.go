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

// Session returns the current ops user and CSRF token (the session is loaded
// by AuthMiddleware into ctx; 401 when absent so the frontend redirects to
// /ops/login, ops-console §4.2).
func (l *SessionLogic) Session() (resp *types.SessionResp, err error) {
	sess := opsauth.SessionFromContext(l.ctx)
	if sess == nil {
		return nil, apperror.Unauthenticated()
	}
	return &types.SessionResp{
		User:      types.OpsUserItem{ID: sess.OpsUserID, Email: sess.Email},
		CSRFToken: sess.CSRFToken,
	}, nil
}
