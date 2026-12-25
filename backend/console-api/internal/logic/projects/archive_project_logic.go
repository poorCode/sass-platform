// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package projects

import (
	"context"

	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type ArchiveProjectLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewArchiveProjectLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ArchiveProjectLogic {
	return &ArchiveProjectLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *ArchiveProjectLogic) ArchiveProject(req *types.ProjectIDReq) (resp *types.ProjectItem, err error) {
	// todo: add your logic here and delete this line

	return
}
