// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package keys

import (
	"context"

	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type DisableKeyLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewDisableKeyLogic(ctx context.Context, svcCtx *svc.ServiceContext) *DisableKeyLogic {
	return &DisableKeyLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *DisableKeyLogic) DisableKey(req *types.KeyIDReq) (resp *types.APIKeyItem, err error) {
	// todo: add your logic here and delete this line

	return
}
