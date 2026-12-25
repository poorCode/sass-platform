// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package quota

import (
	"context"

	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type GetQuotaLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewGetQuotaLogic(ctx context.Context, svcCtx *svc.ServiceContext) *GetQuotaLogic {
	return &GetQuotaLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *GetQuotaLogic) GetQuota(req *types.ProjectIDReq) (resp *types.QuotaResp, err error) {
	// todo: add your logic here and delete this line

	return
}
