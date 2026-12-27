// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package personal

import (
	"context"

	sessionauth "github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type GetPersonalQuotaLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewGetPersonalQuotaLogic(ctx context.Context, svcCtx *svc.ServiceContext) *GetPersonalQuotaLogic {
	return &GetPersonalQuotaLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// GetPersonalQuota returns the session user's effective Personal Quota for
// the current UTC calendar month (Quota Period): effective quota, used pt,
// remaining pt, source, default, period bounds, exhausted flag and the month
// KPI.
func (l *GetPersonalQuotaLogic) GetPersonalQuota() (resp *types.PersonalQuotaResp, err error) {
	view, err := l.svcCtx.PersonalQuota.Get(l.ctx, sessionauth.SessionFromContext(l.ctx))
	if err != nil {
		return nil, err
	}
	return quotaResp(view), nil
}
