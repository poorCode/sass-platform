// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package orgs

import (
	"context"

	"github.com/poorCode/sass-platform/backend/ops-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type ListOrgsLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewListOrgsLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ListOrgsLogic {
	return &ListOrgsLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *ListOrgsLogic) ListOrgs(req *types.OrgListQuery) (resp *types.OrgListResp, err error) {
	// todo: add your logic here and delete this line

	return
}
