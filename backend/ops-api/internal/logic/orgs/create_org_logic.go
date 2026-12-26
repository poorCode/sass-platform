// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package orgs

import (
	"context"

	"github.com/poorCode/sass-platform/backend/ops-api/internal/logic"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/logic/view"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/ops"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type CreateOrgLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewCreateOrgLogic(ctx context.Context, svcCtx *svc.ServiceContext) *CreateOrgLogic {
	return &CreateOrgLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// CreateOrg provisions an Organization plus its first Owner invitation and
// returns the one-time invite link and token.
func (l *CreateOrgLogic) CreateOrg(req *types.CreateOrgReq) (resp *types.OrgCreatedResp, err error) {
	actor, err := logic.ActorFromContext(l.ctx)
	if err != nil {
		return nil, err
	}
	out, err := l.svcCtx.Ops.CreateOrg(l.ctx, actor, ops.CreateOrgInput{
		Name: req.Name, OwnerEmail: req.OwnerEmail,
	})
	if err != nil {
		return nil, err
	}
	return &types.OrgCreatedResp{
		Org:        view.OrgItem(out.Org),
		InviteLink: out.InviteLink,
		Token:      out.Token,
	}, nil
}
