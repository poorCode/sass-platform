// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package personal

import (
	"context"

	sessionauth "github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
	usagesvc "github.com/poorCode/sass-platform/backend/console-api/internal/usage"

	"github.com/zeromicro/go-zero/core/logx"
)

type GetPersonalUsageLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewGetPersonalUsageLogic(ctx context.Context, svcCtx *svc.ServiceContext) *GetPersonalUsageLogic {
	return &GetPersonalUsageLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// GetPersonalUsage returns the session user's own usage and pt spend over an
// RFC 3339 UTC range of at most 30 days (hour/day buckets, totals, per-model
// slices and the by-model breakdown; optional model filter).
func (l *GetPersonalUsageLogic) GetPersonalUsage(req *types.PersonalUsageQuery) (resp *types.PersonalUsageResp, err error) {
	res, err := l.svcCtx.Usage.QueryPersonalUsage(l.ctx, sessionauth.SessionFromContext(l.ctx), usagesvc.PersonalQueryInput{
		Granularity: req.Granularity, Model: req.Model, From: req.From, To: req.To,
	})
	if err != nil {
		return nil, err
	}
	return personalUsageResp(res), nil
}
