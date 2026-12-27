// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package personal

import (
	"context"

	sessionauth "github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/quotarequests"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type ListPersonalQuotaRequestsLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewListPersonalQuotaRequestsLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ListPersonalQuotaRequestsLogic {
	return &ListPersonalQuotaRequestsLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// ListPersonalQuotaRequests returns the session user's own Quota Requests (all
// statuses, created_at DESC, cursor-paginated).
func (l *ListPersonalQuotaRequestsLogic) ListPersonalQuotaRequests(req *types.PersonalQuotaRequestsQuery) (resp *types.QuotaRequestListResp, err error) {
	page, err := l.svcCtx.QuotaRequests.ListMine(l.ctx, sessionauth.SessionFromContext(l.ctx), quotarequests.ListInput{
		Limit: req.Limit, Cursor: req.Cursor,
	})
	if err != nil {
		return nil, err
	}
	items := make([]types.QuotaRequestItem, len(page.Items))
	for i := range page.Items {
		items[i] = quotaRequestItemFromView(&page.Items[i])
	}
	return &types.QuotaRequestListResp{Items: items, NextCursor: page.NextCursor}, nil
}
