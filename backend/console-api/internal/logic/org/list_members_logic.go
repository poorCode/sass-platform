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

type ListMembersLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewListMembersLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ListMembersLogic {
	return &ListMembersLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// ListMembers returns the current org's active members (cursor-paginated);
// last_login_at is included only for Owner/Admin callers (T-AUD-09).
func (l *ListMembersLogic) ListMembers(req *types.ListQuery) (resp *types.MemberListResp, err error) {
	page, err := l.svcCtx.Org.ListMembers(l.ctx, sessionauth.SessionFromContext(l.ctx), org.ListMembersInput{
		Q: req.Q, Limit: req.Limit, Cursor: req.Cursor,
	})
	if err != nil {
		return nil, err
	}
	items := make([]types.MemberItem, len(page.Items))
	for i := range page.Items {
		items[i] = memberItemFromView(&page.Items[i])
	}
	return &types.MemberListResp{Items: items, NextCursor: page.NextCursor}, nil
}
