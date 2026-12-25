// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package usage

import (
	"context"

	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type GetUsageSummaryLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewGetUsageSummaryLogic(ctx context.Context, svcCtx *svc.ServiceContext) *GetUsageSummaryLogic {
	return &GetUsageSummaryLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *GetUsageSummaryLogic) GetUsageSummary(req *types.UsageSummaryQuery) (resp *types.UsageSummaryResp, err error) {
	// todo: add your logic here and delete this line

	return
}
