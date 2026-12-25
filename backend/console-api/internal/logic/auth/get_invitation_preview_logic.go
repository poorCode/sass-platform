// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package auth

import (
	"context"
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type GetInvitationPreviewLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewGetInvitationPreviewLogic(ctx context.Context, svcCtx *svc.ServiceContext) *GetInvitationPreviewLogic {
	return &GetInvitationPreviewLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// GetInvitationPreview returns the unauthenticated preview of an invitation
// token for the /invite/[token] page (org name, inviter, role, effective
// status, and whether the invited email already has an account). Unknown
// tokens return status "invalid" with empty org/email fields.
func (l *GetInvitationPreviewLogic) GetInvitationPreview(req *types.InvitationTokenReq) (resp *types.InvitationPreviewResp, err error) {
	p, err := l.svcCtx.Auth.PreviewInvitation(l.ctx, req.Token)
	if err != nil {
		return nil, err
	}
	expires := ""
	if !p.ExpiresAt.IsZero() {
		expires = p.ExpiresAt.UTC().Format(time.RFC3339)
	}
	return &types.InvitationPreviewResp{
		Status:     p.Status,
		OrgName:    p.OrgName,
		Inviter:    p.Inviter,
		Role:       p.Role,
		Email:      p.Email,
		HasAccount: p.HasAccount,
		ExpiresAt:  expires,
	}, nil
}
