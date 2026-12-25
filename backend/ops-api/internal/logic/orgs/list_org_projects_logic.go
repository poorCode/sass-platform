// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package orgs

import (
	"context"

	"github.com/poorCode/sass-platform/backend/ops-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type ListOrgProjectsLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewListOrgProjectsLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ListOrgProjectsLogic {
	return &ListOrgProjectsLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *ListOrgProjectsLogic) ListOrgProjects(req *types.OrgIDReq) (resp *types.OrgProjectsResp, err error) {
	// todo: add your logic here and delete this line

	return
}
