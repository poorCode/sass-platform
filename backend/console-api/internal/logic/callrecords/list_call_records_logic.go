// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package callrecords

import (
	"context"

	sessionauth "github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/callrecords"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type ListCallRecordsLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewListCallRecordsLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ListCallRecordsLogic {
	return &ListCallRecordsLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// ListCallRecords returns the current org's call records (filters, cursor,
// sort whitelist, default last 24h).
func (l *ListCallRecordsLogic) ListCallRecords(req *types.CallRecordsQuery) (resp *types.CallRecordListResp, err error) {
	page, err := l.svcCtx.CallRecords.ListRecords(l.ctx, sessionauth.SessionFromContext(l.ctx), callrecords.ListInput{
		Project: req.Project, Key: req.Key, Model: req.Model, Status: req.Status,
		ErrorCode: req.ErrorCode, RequestID: req.RequestID, From: req.From, To: req.To,
		Limit: req.Limit, Cursor: req.Cursor, Sort: req.Sort,
	})
	if err != nil {
		return nil, err
	}
	items := make([]types.CallRecordItem, len(page.Items))
	for i := range page.Items {
		items[i] = recordItemFromView(&page.Items[i])
	}
	return &types.CallRecordListResp{Items: items, NextCursor: page.NextCursor}, nil
}
