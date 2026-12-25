// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package org

import (
	"context"

	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type PatchOrgLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewPatchOrgLogic(ctx context.Context, svcCtx *svc.ServiceContext) *PatchOrgLogic {
	return &PatchOrgLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *PatchOrgLogic) PatchOrg(req *types.PatchOrgReq) (resp *types.OrgItem, err error) {
	// todo: add your logic here and delete this line

	return
}
