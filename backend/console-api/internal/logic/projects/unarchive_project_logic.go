// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package projects

import (
	"context"

	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type UnarchiveProjectLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewUnarchiveProjectLogic(ctx context.Context, svcCtx *svc.ServiceContext) *UnarchiveProjectLogic {
	return &UnarchiveProjectLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *UnarchiveProjectLogic) UnarchiveProject(req *types.ProjectIDReq) (resp *types.ProjectItem, err error) {
	// todo: add your logic here and delete this line

	return
}
