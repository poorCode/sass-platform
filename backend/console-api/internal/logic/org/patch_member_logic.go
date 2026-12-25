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

type PatchMemberLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewPatchMemberLogic(ctx context.Context, svcCtx *svc.ServiceContext) *PatchMemberLogic {
	return &PatchMemberLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// PatchMember changes a member's role (Owner/Admin for non-Owner targets;
// Owner-only for granting/revoking Owner; password confirmation for demoting
// an Owner; 409 last_owner protection).
func (l *PatchMemberLogic) PatchMember(req *types.PatchMemberReq) (resp *types.MemberItem, err error) {
	info := httpmw.ClientInfoFromContext(l.ctx)
	out, err := l.svcCtx.Org.PatchMember(l.ctx, sessionauth.SessionFromContext(l.ctx), org.PatchMemberInput{
		MemberID: req.ID, Role: req.Role, Password: req.Password,
		IP: info.IP, UserAgent: info.UserAgent,
	})
	if err != nil {
		return nil, err
	}
	item := memberItemFromView(out)
	return &item, nil
}
