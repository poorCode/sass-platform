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

type GetUsageLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewGetUsageLogic(ctx context.Context, svcCtx *svc.ServiceContext) *GetUsageLogic {
	return &GetUsageLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// GetUsage returns usage buckets by project/key/model over a ≤366-day range.
func (l *GetUsageLogic) GetUsage(req *types.UsageQuery) (resp *types.UsageResp, err error) {
	res, err := l.svcCtx.Usage.QueryUsage(l.ctx, sessionauth.SessionFromContext(l.ctx), usagesvc.QueryInput{
		Granularity: req.Granularity, Dimension: req.Dimension,
		Project: req.Project, Key: req.Key, Model: req.Model, From: req.From, To: req.To,
	})
	if err != nil {
		return nil, err
	}
	buckets := make([]types.UsageBucket, len(res.Buckets))
	for i := range res.Buckets {
		buckets[i] = bucketFromView(&res.Buckets[i])
	}
	return &types.UsageResp{Granularity: res.Granularity, Dimension: res.Dimension, Buckets: buckets}, nil
}
