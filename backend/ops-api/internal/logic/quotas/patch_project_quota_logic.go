// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package quotas

import (
	"context"

	"github.com/poorCode/sass-platform/backend/ops-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type PatchProjectQuotaLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewPatchProjectQuotaLogic(ctx context.Context, svcCtx *svc.ServiceContext) *PatchProjectQuotaLogic {
	return &PatchProjectQuotaLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *PatchProjectQuotaLogic) PatchProjectQuota(req *types.PatchQuotaReq) (resp *types.QuotaResp, err error) {
	// todo: add your logic here and delete this line

	return
}
