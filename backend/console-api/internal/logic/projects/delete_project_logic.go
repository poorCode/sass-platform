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

type DeleteProjectLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewDeleteProjectLogic(ctx context.Context, svcCtx *svc.ServiceContext) *DeleteProjectLogic {
	return &DeleteProjectLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// DeleteProject soft-deletes the project and revokes+soft-deletes its keys;
// requires the caller's current password.
func (l *DeleteProjectLogic) DeleteProject(req *types.DeleteProjectReq) (resp *types.StatusResp, err error) {
	info := httpmw.ClientInfoFromContext(l.ctx)
	if err := l.svcCtx.Projects.DeleteProject(l.ctx, sessionauth.SessionFromContext(l.ctx), projects.DeleteInput{
		ID: req.ID, Password: req.Password, IP: info.IP, UserAgent: info.UserAgent,
	}); err != nil {
		return nil, err
	}
	return &types.StatusResp{Status: "ok"}, nil
}
