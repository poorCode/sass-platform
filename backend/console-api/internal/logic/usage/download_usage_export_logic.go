// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package usage

import (
	"context"

	sessionauth "github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
	usagesvc "github.com/poorCode/sass-platform/backend/console-api/internal/usage"

	"github.com/zeromicro/go-zero/core/logx"
)

type DownloadUsageExportLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewDownloadUsageExportLogic(ctx context.Context, svcCtx *svc.ServiceContext) *DownloadUsageExportLogic {
	return &DownloadUsageExportLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// DownloadUsageExport resolves the completed CSV file for streaming by the
// handler.
func (l *DownloadUsageExportLogic) DownloadUsageExport(req *types.ExportIDReq) (*usagesvc.ExportFile, error) {
	return l.svcCtx.Usage.DownloadExport(l.ctx, sessionauth.SessionFromContext(l.ctx), req.ID)
}
