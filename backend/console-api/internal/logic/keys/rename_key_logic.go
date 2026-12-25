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

type RenameKeyLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewRenameKeyLogic(ctx context.Context, svcCtx *svc.ServiceContext) *RenameKeyLogic {
	return &RenameKeyLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// RenameKey renames a key; archived projects 409 project_archived.
func (l *RenameKeyLogic) RenameKey(req *types.PatchKeyReq) (resp *types.APIKeyItem, err error) {
	info := httpmw.ClientInfoFromContext(l.ctx)
	out, err := l.svcCtx.Keys.RenameKey(l.ctx, sessionauth.SessionFromContext(l.ctx), keys.RenameInput{
		KeyID: req.ID, Name: req.Name, IP: info.IP, UserAgent: info.UserAgent,
	})
	if err != nil {
		return nil, err
	}
	item := keyItemFromView(out)
	return &item, nil
}
