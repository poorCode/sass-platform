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

type PatchMemberPersonalQuotaLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewPatchMemberPersonalQuotaLogic(ctx context.Context, svcCtx *svc.ServiceContext) *PatchMemberPersonalQuotaLogic {
	return &PatchMemberPersonalQuotaLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// PatchMemberPersonalQuota sets a member's monthly Personal Quota in micro-pt
// (Owner/Admin only; instant effect; audited personal_quota.update) and
// returns the updated member summary.
func (l *PatchMemberPersonalQuotaLogic) PatchMemberPersonalQuota(req *types.PatchMemberPersonalQuotaReq) (resp *types.MemberItem, err error) {
	info := httpmw.ClientInfoFromContext(l.ctx)
	out, err := l.svcCtx.Org.PatchMemberPersonalQuota(l.ctx, sessionauth.SessionFromContext(l.ctx), org.PatchPersonalQuotaInput{
		MemberID: req.ID, MonthlyPTMicro: req.MonthlyPTMicro,
		IP: info.IP, UserAgent: info.UserAgent,
	})
	if err != nil {
		return nil, err
	}
	item := memberItemFromView(out)
	return &item, nil
}
