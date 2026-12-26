// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package health

import (
	"context"

	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
	"github.com/poorCode/sass-platform/backend/internal/apperror"

	"github.com/zeromicro/go-zero/core/logx"
)

type ReadyzLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewReadyzLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ReadyzLogic {
	return &ReadyzLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *ReadyzLogic) Readyz() (resp *types.HealthResp, err error) {
	// Refresh the infrastructure availability / connection-pool metrics
	// (observability.md §3.5) on every readiness probe.
	l.svcCtx.Metrics.RecordInfraHealth(l.ctx, l.svcCtx.DB, l.svcCtx.RDS)
	// Readiness requires both dependencies reachable: a pod with a dead PG
	// or Redis must leave the Service endpoints (deployment.md §9 item 5).
	if l.svcCtx.DB != nil {
		if pingErr := l.svcCtx.DB.PingContext(l.ctx); pingErr != nil {
			return nil, apperror.New("service_unavailable", "")
		}
	}
	if l.svcCtx.RDS != nil && !l.svcCtx.RDS.PingCtx(l.ctx) {
		return nil, apperror.New("service_unavailable", "")
	}
	return &types.HealthResp{Status: "ready"}, nil
}
