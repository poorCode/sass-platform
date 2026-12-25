// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package keys

import (
	"context"

	sessionauth "github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/keys"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type ListKeysLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewListKeysLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ListKeysLogic {
	return &ListKeysLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// ListKeys returns a project's key metadata (cursor, no plaintext).
func (l *ListKeysLogic) ListKeys(req *types.ListKeysReq) (resp *types.APIKeyListResp, err error) {
	page, err := l.svcCtx.Keys.ListKeys(l.ctx, sessionauth.SessionFromContext(l.ctx), keys.ListInput{
		ProjectID: req.ID, Limit: req.Limit, Cursor: req.Cursor,
	})
	if err != nil {
		return nil, err
	}
	return keyListResp(page), nil
}
