// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package models

import (
	"context"

	"github.com/poorCode/sass-platform/backend/ops-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type PatchModelLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewPatchModelLogic(ctx context.Context, svcCtx *svc.ServiceContext) *PatchModelLogic {
	return &PatchModelLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *PatchModelLogic) PatchModel(req *types.PatchModelReq) (resp *types.ModelItem, err error) {
	// todo: add your logic here and delete this line

	return
}
