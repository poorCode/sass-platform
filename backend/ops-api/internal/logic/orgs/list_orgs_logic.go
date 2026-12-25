// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package orgs

import (
	"context"

	"github.com/poorCode/sass-platform/backend/ops-api/internal/logic/view"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/ops"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type ListOrgsLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewListOrgsLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ListOrgsLogic {
	return &ListOrgsLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// ListOrgs lists Organizations with optional status/q filters, cursor
// pagination and member/project counts.
func (l *ListOrgsLogic) ListOrgs(req *types.OrgListQuery) (resp *types.OrgListResp, err error) {
	page, err := l.svcCtx.Ops.ListOrgs(l.ctx, ops.ListOrgsInput{
		Status: req.Status, Q: req.Q, Limit: req.Limit, Cursor: req.Cursor,
	})
	if err != nil {
		return nil, err
	}
	items := make([]types.OrgItem, len(page.Items))
	for i, o := range page.Items {
		items[i] = view.OrgItem(o)
	}
	return &types.OrgListResp{Items: items, NextCursor: page.NextCursor}, nil
}
