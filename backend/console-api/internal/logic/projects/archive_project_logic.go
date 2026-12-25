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

// ArchiveProject archives a project (read-only; its keys fail auth
// immediately).
func (l *ArchiveProjectLogic) ArchiveProject(req *types.ProjectIDReq) (resp *types.ProjectItem, err error) {
	info := httpmw.ClientInfoFromContext(l.ctx)
	out, err := l.svcCtx.Projects.ArchiveProject(l.ctx, sessionauth.SessionFromContext(l.ctx), projects.ArchiveInput{
		ID: req.ID, IP: info.IP, UserAgent: info.UserAgent,
	})
	if err != nil {
		return nil, err
	}
	return projectItemFromView(out), nil
}
