// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package personal

import (
	"context"

	sessionauth "github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/personalkeys"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
	"github.com/poorCode/sass-platform/backend/internal/httpmw"

	"github.com/zeromicro/go-zero/core/logx"
)

type CreatePersonalAPIKeyLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewCreatePersonalAPIKeyLogic(ctx context.Context, svcCtx *svc.ServiceContext) *CreatePersonalAPIKeyLogic {
	return &CreatePersonalAPIKeyLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// CreatePersonalAPIKey creates the caller's Personal API Key and returns its
// plaintext once.
func (l *CreatePersonalAPIKeyLogic) CreatePersonalAPIKey() (resp *types.PersonalAPIKeySecretResp, err error) {
	info := httpmw.ClientInfoFromContext(l.ctx)
	out, err := l.svcCtx.PersonalKeys.Create(l.ctx, sessionauth.SessionFromContext(l.ctx), personalkeys.Input{
		IP: info.IP, UserAgent: info.UserAgent,
	})
	if err != nil {
		return nil, err
	}
	return keySecretResp(out), nil
}
