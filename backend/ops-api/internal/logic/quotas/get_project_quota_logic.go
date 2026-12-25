// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package quotas

import (
	"context"

	"github.com/poorCode/sass-platform/backend/ops-api/internal/logic/view"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type GetProjectQuotaLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewGetProjectQuotaLogic(ctx context.Context, svcCtx *svc.ServiceContext) *GetProjectQuotaLogic {
	return &GetProjectQuotaLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// GetProjectQuota returns the effective quota, project version and 30d peaks.
func (l *GetProjectQuotaLogic) GetProjectQuota(req *types.ProjectIDReq) (resp *types.QuotaResp, err error) {
	q, err := l.svcCtx.Ops.GetProjectQuota(l.ctx, req.ID)
	if err != nil {
		return nil, err
	}
	out := view.QuotaResp(*q)
	return &out, nil
}
