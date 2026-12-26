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

// CreateUsageExport creates an asynchronous CSV export job (Idempotency-Key
// handled by the handler).
func (l *CreateUsageExportLogic) CreateUsageExport(req *types.CreateExportReq) (resp *types.ExportJobResp, err error) {
	job, err := l.svcCtx.Usage.CreateExport(l.ctx, sessionauth.SessionFromContext(l.ctx), usagesvc.CreateExportInput{
		Granularity: req.Granularity, Project: req.Project, Key: req.Key, Model: req.Model,
		From: req.From, To: req.To,
	})
	if err != nil {
		return nil, err
	}
	return exportJobRespFromView(job), nil
}
