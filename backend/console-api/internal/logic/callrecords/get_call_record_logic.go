// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package callrecords

import (
	"context"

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

func (l *GetCallRecordLogic) GetCallRecord(req *types.CallRecordDetailReq) (resp *types.CallRecordDetailResp, err error) {
	// todo: add your logic here and delete this line

	return
}
