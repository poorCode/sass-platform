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

type PatchProjectLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewPatchProjectLogic(ctx context.Context, svcCtx *svc.ServiceContext) *PatchProjectLogic {
	return &PatchProjectLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// PatchProject renames a project; archived projects are 409 project_archived.
func (l *PatchProjectLogic) PatchProject(req *types.PatchProjectReq) (resp *types.ProjectItem, err error) {
	info := httpmw.ClientInfoFromContext(l.ctx)
	out, err := l.svcCtx.Projects.PatchProject(l.ctx, sessionauth.SessionFromContext(l.ctx), projects.PatchInput{
		ID: req.ID, Name: req.Name, IP: info.IP, UserAgent: info.UserAgent,
	})
	if err != nil {
		return nil, err
	}
	return projectItemFromView(out), nil
}
