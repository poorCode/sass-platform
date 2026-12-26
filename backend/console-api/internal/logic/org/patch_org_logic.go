// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package org

import (
	"context"

	sessionauth "github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/org"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
	"github.com/poorCode/sass-platform/backend/internal/httpmw"

	"github.com/zeromicro/go-zero/core/logx"
)

type PatchOrgLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewPatchOrgLogic(ctx context.Context, svcCtx *svc.ServiceContext) *PatchOrgLogic {
	return &PatchOrgLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// PatchOrg renames the session's current org (Owner/Admin) and audits
// org.renamed.
func (l *PatchOrgLogic) PatchOrg(req *types.PatchOrgReq) (resp *types.OrgItem, err error) {
	info := httpmw.ClientInfoFromContext(l.ctx)
	out, err := l.svcCtx.Org.RenameOrg(l.ctx, sessionauth.SessionFromContext(l.ctx), org.RenameOrgInput{
		Name: req.Name, IP: info.IP, UserAgent: info.UserAgent,
	})
	if err != nil {
		return nil, err
	}
	return orgItemFromView(out), nil
}
