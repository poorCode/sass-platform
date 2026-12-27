// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package quotarequests

import (
	"context"

	sessionauth "github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/quotarequests"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type ListQuotaRequestsLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewListQuotaRequestsLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ListQuotaRequestsLogic {
	return &ListQuotaRequestsLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// ListQuotaRequests returns the Organization's Quota Requests (Owner/Admin
// only) with the status filter (default pending; all) and cursor pagination.
func (l *ListQuotaRequestsLogic) ListQuotaRequests(req *types.QuotaRequestsQuery) (resp *types.AdminQuotaRequestListResp, err error) {
	page, err := l.svcCtx.QuotaRequests.ListAdmin(l.ctx, sessionauth.SessionFromContext(l.ctx), quotarequests.AdminListInput{
		Status: req.Status, Limit: req.Limit, Cursor: req.Cursor,
	})
	if err != nil {
		return nil, err
	}
	items := make([]types.AdminQuotaRequestItem, len(page.Items))
	for i := range page.Items {
		items[i] = adminQuotaRequestItemFromView(&page.Items[i])
	}
	return &types.AdminQuotaRequestListResp{Items: items, NextCursor: page.NextCursor}, nil
}
