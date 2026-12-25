// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package orgs

import (
	"context"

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

func (l *ResumeOrgLogic) ResumeOrg(req *types.OrgIDReq) (resp *types.OrgItem, err error) {
	// todo: add your logic here and delete this line

	return
}
