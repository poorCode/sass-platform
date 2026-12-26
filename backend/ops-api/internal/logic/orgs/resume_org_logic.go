// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package orgs

import (
	"context"

	"github.com/poorCode/sass-platform/backend/ops-api/internal/logic"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/logic/view"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type ResumeOrgLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewResumeOrgLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ResumeOrgLogic {
	return &ResumeOrgLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// ResumeOrg transitions an Organization suspended → active (dual-written).
func (l *ResumeOrgLogic) ResumeOrg(req *types.OrgIDReq) (resp *types.OrgItem, err error) {
	actor, err := logic.ActorFromContext(l.ctx)
	if err != nil {
		return nil, err
	}
	o, err := l.svcCtx.Ops.ResumeOrg(l.ctx, actor, req.ID)
	if err != nil {
		return nil, err
	}
	item := view.OrgItem(*o)
	return &item, nil
}
