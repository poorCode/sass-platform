// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package usage

import (
	"context"

	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type CreateUsageExportLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewCreateUsageExportLogic(ctx context.Context, svcCtx *svc.ServiceContext) *CreateUsageExportLogic {
	return &CreateUsageExportLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *CreateUsageExportLogic) CreateUsageExport(req *types.CreateExportReq) (resp *types.ExportJobResp, err error) {
	// todo: add your logic here and delete this line

	return
}
