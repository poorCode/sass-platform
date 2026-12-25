// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package keys

import (
	"context"

	sessionauth "github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/keys"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
	"github.com/poorCode/sass-platform/backend/internal/httpmw"

	"github.com/zeromicro/go-zero/core/logx"
)

type RotateKeyLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewRotateKeyLogic(ctx context.Context, svcCtx *svc.ServiceContext) *RotateKeyLogic {
	return &RotateKeyLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// RotateKey atomically creates a replacement key (plaintext returned once)
// and revokes the old key.
func (l *RotateKeyLogic) RotateKey(req *types.KeyIDReq) (resp *types.APIKeySecretResp, err error) {
	info := httpmw.ClientInfoFromContext(l.ctx)
	out, err := l.svcCtx.Keys.RotateKey(l.ctx, sessionauth.SessionFromContext(l.ctx), keys.KeyActionInput{
		KeyID: req.ID, IP: info.IP, UserAgent: info.UserAgent,
	})
	if err != nil {
		return nil, err
	}
	return keySecretResp(out), nil
}
