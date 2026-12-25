// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package models

import (
	"context"

	"github.com/poorCode/sass-platform/backend/ops-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type ListModelPricesLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewListModelPricesLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ListModelPricesLogic {
	return &ListModelPricesLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *ListModelPricesLogic) ListModelPrices(req *types.ModelIDReq) (resp *types.ModelPricesResp, err error) {
	// todo: add your logic here and delete this line

	return
}
