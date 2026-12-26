// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package orgs

import (
	"context"

	"github.com/poorCode/sass-platform/backend/ops-api/internal/logic/view"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type GetOrgLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewGetOrgLogic(ctx context.Context, svcCtx *svc.ServiceContext) *GetOrgLogic {
	return &GetOrgLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// GetOrg returns one Organization with member/project counts.
func (l *GetOrgLogic) GetOrg(req *types.OrgIDReq) (resp *types.OrgItem, err error) {
	o, err := l.svcCtx.Ops.GetOrg(l.ctx, req.ID)
	if err != nil {
		return nil, err
	}
	item := view.OrgItem(*o)
	return &item, nil
}
