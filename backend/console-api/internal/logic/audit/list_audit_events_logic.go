// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package audit

import (
	"context"

	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type ListAuditEventsLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewListAuditEventsLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ListAuditEventsLogic {
	return &ListAuditEventsLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *ListAuditEventsLogic) ListAuditEvents(req *types.AuditEventsQuery) (resp *types.AuditEventListResp, err error) {
	// todo: add your logic here and delete this line

	return
}
