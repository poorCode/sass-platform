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

type ListOrgProjectsLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewListOrgProjectsLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ListOrgProjectsLogic {
	return &ListOrgProjectsLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// ListOrgProjects lists one Organization's projects with cursor pagination.
func (l *ListOrgProjectsLogic) ListOrgProjects(req *types.ListOrgProjectsReq) (resp *types.OrgProjectsResp, err error) {
	page, err := l.svcCtx.Ops.ListOrgProjects(l.ctx, ops.ListOrgProjectsInput{
		OrgID: req.ID, Limit: req.Limit, Cursor: req.Cursor,
	})
	if err != nil {
		return nil, err
	}
	items := make([]types.OrgProjectItem, len(page.Items))
	for i, p := range page.Items {
		items[i] = view.OrgProjectItem(p)
	}
	return &types.OrgProjectsResp{Items: items, NextCursor: page.NextCursor}, nil
}
