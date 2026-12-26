// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package quota

import (
	"context"

	sessionauth "github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type GetQuotaLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewGetQuotaLogic(ctx context.Context, svcCtx *svc.ServiceContext) *GetQuotaLogic {
	return &GetQuotaLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// GetQuota returns the project's effective quota and 30-day peak usage
// (read-only in v1).
func (l *GetQuotaLogic) GetQuota(req *types.ProjectIDReq) (resp *types.QuotaResp, err error) {
	q, err := l.svcCtx.Quota.GetProjectQuota(l.ctx, sessionauth.SessionFromContext(l.ctx), req.ID)
	if err != nil {
		return nil, err
	}
	return &types.QuotaResp{
		RPM:               q.RPM,
		TPM:               q.TPM,
		Concurrency:       q.Concurrency,
		MonthlyTokenQuota: q.MonthlyTokenQuota,
		Peak30d:           types.QuotaPeak{Requests: q.Peak30dRequests, Tokens: q.Peak30dTokens},
	}, nil
}
