// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package keys

import (
	"context"

	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type KeyEventsLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewKeyEventsLogic(ctx context.Context, svcCtx *svc.ServiceContext) *KeyEventsLogic {
	return &KeyEventsLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *KeyEventsLogic) KeyEvents(req *types.KeyEventsReq) (resp *types.AuditEventListResp, err error) {
	// todo: add your logic here and delete this line

	return
}
