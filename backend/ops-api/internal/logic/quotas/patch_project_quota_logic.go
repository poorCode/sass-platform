// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package quotas

import (
	"context"

	"github.com/poorCode/sass-platform/backend/ops-api/internal/logic"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/logic/view"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/ops"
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

// PatchProjectQuota updates a project's quota under optimistic locking, then
// invalidates the quota cache and bumps catalog:version.
func (l *PatchProjectQuotaLogic) PatchProjectQuota(req *types.PatchQuotaReq) (resp *types.QuotaResp, err error) {
	actor, err := logic.ActorFromContext(l.ctx)
	if err != nil {
		return nil, err
	}
	q, err := l.svcCtx.Ops.PatchProjectQuota(l.ctx, actor, ops.PatchQuotaInput{
		ProjectID:         req.ID,
		RPM:               req.RPM,
		TPM:               req.TPM,
		Concurrency:       req.Concurrency,
		MonthlyTokenQuota: req.MonthlyTokenQuota,
		ProjectVersion:    req.ProjectVersion,
	})
	if err != nil {
		return nil, err
	}
	out := view.QuotaResp(*q)
	return &out, nil
}
