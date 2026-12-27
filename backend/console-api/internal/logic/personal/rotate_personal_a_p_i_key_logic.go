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

type RotatePersonalAPIKeyLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewRotatePersonalAPIKeyLogic(ctx context.Context, svcCtx *svc.ServiceContext) *RotatePersonalAPIKeyLogic {
	return &RotatePersonalAPIKeyLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// RotatePersonalAPIKey atomically creates a replacement key (plaintext
// returned once) and revokes the old key.
func (l *RotatePersonalAPIKeyLogic) RotatePersonalAPIKey() (resp *types.PersonalAPIKeySecretResp, err error) {
	info := httpmw.ClientInfoFromContext(l.ctx)
	out, err := l.svcCtx.PersonalKeys.Rotate(l.ctx, sessionauth.SessionFromContext(l.ctx), personalkeys.Input{
		IP: info.IP, UserAgent: info.UserAgent,
	})
	if err != nil {
		return nil, err
	}
	return keySecretResp(out), nil
}
