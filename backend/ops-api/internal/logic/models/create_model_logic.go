// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package models

import (
	"context"

	"github.com/poorCode/sass-platform/backend/ops-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type CreateModelLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewCreateModelLogic(ctx context.Context, svcCtx *svc.ServiceContext) *CreateModelLogic {
	return &CreateModelLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *CreateModelLogic) CreateModel(req *types.CreateModelReq) (resp *types.ModelItem, err error) {
	// todo: add your logic here and delete this line

	return
}
