// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package projects

import (
	"context"

	sessionauth "github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type GetProjectLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewGetProjectLogic(ctx context.Context, svcCtx *svc.ServiceContext) *GetProjectLogic {
	return &GetProjectLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// GetProject returns one project of the current org (cross-org ids are 404).
func (l *GetProjectLogic) GetProject(req *types.ProjectIDReq) (resp *types.ProjectItem, err error) {
	out, err := l.svcCtx.Projects.GetProject(l.ctx, sessionauth.SessionFromContext(l.ctx), req.ID)
	if err != nil {
		return nil, err
	}
	return projectItemFromView(out), nil
}
