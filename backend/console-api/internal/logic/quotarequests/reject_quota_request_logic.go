// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package quotarequests

import (
	"context"

	sessionauth "github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/quotarequests"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
	"github.com/poorCode/sass-platform/backend/internal/httpmw"

	"github.com/zeromicro/go-zero/core/logx"
)

type RejectQuotaRequestLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewRejectQuotaRequestLogic(ctx context.Context, svcCtx *svc.ServiceContext) *RejectQuotaRequestLogic {
	return &RejectQuotaRequestLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// RejectQuotaRequest rejects a pending Quota Request with an optional note
// (Owner/Admin only; not own request; the member's quota is unchanged).
func (l *RejectQuotaRequestLogic) RejectQuotaRequest(req *types.RejectQuotaRequestReq) (resp *types.AdminQuotaRequestItem, err error) {
	info := httpmw.ClientInfoFromContext(l.ctx)
	out, err := l.svcCtx.QuotaRequests.Reject(l.ctx, sessionauth.SessionFromContext(l.ctx), quotarequests.DecideInput{
		RequestID: req.ID, Note: req.Note, IP: info.IP, UserAgent: info.UserAgent,
	})
	if err != nil {
		return nil, err
	}
	item := adminQuotaRequestItemFromView(out)
	return &item, nil
}
