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

// KeyEvents returns the audit events targeting one API key (cursor).
func (l *KeyEventsLogic) KeyEvents(req *types.KeyEventsReq) (resp *types.AuditEventListResp, err error) {
	page, err := l.svcCtx.Keys.KeyEvents(l.ctx, sessionauth.SessionFromContext(l.ctx), keys.EventsInput{
		KeyID: req.ID, Limit: req.Limit, Cursor: req.Cursor,
	})
	if err != nil {
		return nil, err
	}
	items := make([]types.AuditEventItem, len(page.Items))
	for i := range page.Items {
		items[i] = auditEventItemFromView(page.Items[i])
	}
	return &types.AuditEventListResp{Items: items, NextCursor: page.NextCursor}, nil
}
