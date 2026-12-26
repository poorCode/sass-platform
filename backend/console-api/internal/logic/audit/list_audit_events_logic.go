// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package audit

import (
	"context"
	"time"

	auditsvc "github.com/poorCode/sass-platform/backend/console-api/internal/audit"
	sessionauth "github.com/poorCode/sass-platform/backend/console-api/internal/auth"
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

// ListAuditEvents returns the current org's audit events (Owner/Admin).
func (l *ListAuditEventsLogic) ListAuditEvents(req *types.AuditEventsQuery) (resp *types.AuditEventListResp, err error) {
	page, err := l.svcCtx.Audit.ListEvents(l.ctx, sessionauth.SessionFromContext(l.ctx), auditsvc.ListInput{
		From: req.From, To: req.To, Actor: req.Actor, Action: req.Action, Target: req.Target,
		Limit: req.Limit, Cursor: req.Cursor,
	})
	if err != nil {
		return nil, err
	}
	items := make([]types.AuditEventItem, len(page.Items))
	for i := range page.Items {
		ev := page.Items[i]
		before := ev.Before
		if before == nil {
			before = map[string]interface{}{}
		}
		after := ev.After
		if after == nil {
			after = map[string]interface{}{}
		}
		items[i] = types.AuditEventItem{
			EventID:    ev.EventID,
			Actor:      ev.Actor,
			Action:     ev.Action,
			TargetType: ev.TargetType,
			TargetID:   ev.TargetID,
			Before:     before,
			After:      after,
			IP:         ev.IP,
			UserAgent:  ev.UserAgent,
			CreatedAt:  ev.CreatedAt.UTC().Format(time.RFC3339),
		}
	}
	return &types.AuditEventListResp{Items: items, NextCursor: page.NextCursor}, nil
}
