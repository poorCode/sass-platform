// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package projects

import (
	"context"

	sessionauth "github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/projects"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
	"github.com/poorCode/sass-platform/backend/internal/httpmw"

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

// UnarchiveProject restores an archived project to active.
func (l *UnarchiveProjectLogic) UnarchiveProject(req *types.ProjectIDReq) (resp *types.ProjectItem, err error) {
	info := httpmw.ClientInfoFromContext(l.ctx)
	out, err := l.svcCtx.Projects.UnarchiveProject(l.ctx, sessionauth.SessionFromContext(l.ctx), projects.ArchiveInput{
		ID: req.ID, IP: info.IP, UserAgent: info.UserAgent,
	})
	if err != nil {
		return nil, err
	}
	return projectItemFromView(out), nil
}
