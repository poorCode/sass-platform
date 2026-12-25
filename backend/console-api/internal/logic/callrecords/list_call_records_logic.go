// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package callrecords

import (
	"context"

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

func (l *ListCallRecordsLogic) ListCallRecords(req *types.CallRecordsQuery) (resp *types.CallRecordListResp, err error) {
	// todo: add your logic here and delete this line

	return
}
