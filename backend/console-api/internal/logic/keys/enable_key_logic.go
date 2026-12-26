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

type EnableKeyLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewEnableKeyLogic(ctx context.Context, svcCtx *svc.ServiceContext) *EnableKeyLogic {
	return &EnableKeyLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// EnableKey enables a key (disabled -> active; immediate effect).
func (l *EnableKeyLogic) EnableKey(req *types.KeyIDReq) (resp *types.APIKeyItem, err error) {
	info := httpmw.ClientInfoFromContext(l.ctx)
	out, err := l.svcCtx.Keys.EnableKey(l.ctx, sessionauth.SessionFromContext(l.ctx), keys.KeyActionInput{
		KeyID: req.ID, IP: info.IP, UserAgent: info.UserAgent,
	})
	if err != nil {
		return nil, err
	}
	item := keyItemFromView(out)
	return &item, nil
}
