// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package personal

import (
	"context"

	sessionauth "github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type GetPersonalAPIKeyLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewGetPersonalAPIKeyLogic(ctx context.Context, svcCtx *svc.ServiceContext) *GetPersonalAPIKeyLogic {
	return &GetPersonalAPIKeyLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// GetPersonalAPIKey returns the session user's current non-revoked Personal
// API Key metadata (null when none) and whether an active Project exists.
func (l *GetPersonalAPIKeyLogic) GetPersonalAPIKey() (resp *types.PersonalAPIKeyResp, err error) {
	view, err := l.svcCtx.PersonalKeys.Get(l.ctx, sessionauth.SessionFromContext(l.ctx))
	if err != nil {
		return nil, err
	}
	return keyResp(view), nil
}
