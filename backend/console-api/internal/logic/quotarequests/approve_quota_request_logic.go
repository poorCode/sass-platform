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

type ApproveQuotaRequestLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewApproveQuotaRequestLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ApproveQuotaRequestLogic {
	return &ApproveQuotaRequestLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// ApproveQuotaRequest approves a pending Quota Request (Owner/Admin only; not
// own request) and sets the member's Personal Quota to the requested value.
func (l *ApproveQuotaRequestLogic) ApproveQuotaRequest(req *types.QuotaRequestIDReq) (resp *types.AdminQuotaRequestItem, err error) {
	info := httpmw.ClientInfoFromContext(l.ctx)
	out, err := l.svcCtx.QuotaRequests.Approve(l.ctx, sessionauth.SessionFromContext(l.ctx), quotarequests.DecideInput{
		RequestID: req.ID, IP: info.IP, UserAgent: info.UserAgent,
	})
	if err != nil {
		return nil, err
	}
	item := adminQuotaRequestItemFromView(out)
	return &item, nil
}
