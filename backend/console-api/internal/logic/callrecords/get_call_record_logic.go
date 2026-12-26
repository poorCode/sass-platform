// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package callrecords

import (
	"context"

	sessionauth "github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type GetCallRecordLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewGetCallRecordLogic(ctx context.Context, svcCtx *svc.ServiceContext) *GetCallRecordLogic {
	return &GetCallRecordLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// GetCallRecord returns one call record with its UsageEvent locator.
func (l *GetCallRecordLogic) GetCallRecord(req *types.CallRecordDetailReq) (resp *types.CallRecordDetailResp, err error) {
	detail, err := l.svcCtx.CallRecords.GetRecord(l.ctx, sessionauth.SessionFromContext(l.ctx), req.RequestID)
	if err != nil {
		return nil, err
	}
	return &types.CallRecordDetailResp{
		Record:          recordItemFromView(&detail.Record),
		UsageEventFound: detail.UsageEventFound,
		UsageEvent: types.UsageEventLocator{
			RequestID: detail.UsageEvent.RequestID,
			Found:     detail.UsageEvent.Found,
			Status:    detail.UsageEvent.Status,
		},
	}, nil
}
