// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package projects

import (
	"context"

	sessionauth "github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/projects"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type ListProjectsLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewListProjectsLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ListProjectsLogic {
	return &ListProjectsLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// ListProjects returns the current org's non-deleted projects (cursor).
func (l *ListProjectsLogic) ListProjects(req *types.ListQuery) (resp *types.ProjectListResp, err error) {
	page, err := l.svcCtx.Projects.ListProjects(l.ctx, sessionauth.SessionFromContext(l.ctx), projects.ListInput{
		Q: req.Q, Limit: req.Limit, Cursor: req.Cursor,
	})
	if err != nil {
		return nil, err
	}
	return projectListResp(page), nil
}
