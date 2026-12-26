// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package usage

import (
	"context"

	sessionauth "github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type GetUsageExportLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewGetUsageExportLogic(ctx context.Context, svcCtx *svc.ServiceContext) *GetUsageExportLogic {
	return &GetUsageExportLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// GetUsageExport returns one export job's status and download link.
func (l *GetUsageExportLogic) GetUsageExport(req *types.ExportIDReq) (resp *types.ExportJobResp, err error) {
	job, err := l.svcCtx.Usage.GetExport(l.ctx, sessionauth.SessionFromContext(l.ctx), req.ID)
	if err != nil {
		return nil, err
	}
	return exportJobRespFromView(job), nil
}
