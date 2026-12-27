// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package org

import (
	"context"

	sessionauth "github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/org"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type ListInvitationsLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewListInvitationsLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ListInvitationsLogic {
	return &ListInvitationsLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// ListInvitations returns the current org's invitations (all statuses),
// cursor-paginated, newest first.
func (l *ListInvitationsLogic) ListInvitations(req *types.ListQuery) (resp *types.InvitationListResp, err error) {
	page, err := l.svcCtx.Org.ListInvitations(l.ctx, sessionauth.SessionFromContext(l.ctx), org.ListInvitationsInput{
		Q: req.Q, Limit: req.Limit, Cursor: req.Cursor,
	})
	if err != nil {
		return nil, err
	}
	items := make([]types.InvitationItem, len(page.Items))
	for i := range page.Items {
		items[i] = invitationItemFromView(page.Items[i])
	}
	return &types.InvitationListResp{Items: items, NextCursor: page.NextCursor}, nil
}
