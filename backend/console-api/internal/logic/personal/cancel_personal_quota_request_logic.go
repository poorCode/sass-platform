// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package personal

import (
	"context"

	sessionauth "github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/quotarequests"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
	"github.com/poorCode/sass-platform/backend/internal/httpmw"

	"github.com/zeromicro/go-zero/core/logx"
)

type CancelPersonalQuotaRequestLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewCancelPersonalQuotaRequestLogic(ctx context.Context, svcCtx *svc.ServiceContext) *CancelPersonalQuotaRequestLogic {
	return &CancelPersonalQuotaRequestLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// CancelPersonalQuotaRequest cancels the session user's own pending Quota
// Request (non-pending 409 conflict; other members' / cross-org 404).
func (l *CancelPersonalQuotaRequestLogic) CancelPersonalQuotaRequest(req *types.QuotaRequestIDReq) (resp *types.QuotaRequestItem, err error) {
	info := httpmw.ClientInfoFromContext(l.ctx)
	out, err := l.svcCtx.QuotaRequests.Cancel(l.ctx, sessionauth.SessionFromContext(l.ctx), quotarequests.DecideInput{
		RequestID: req.ID, IP: info.IP, UserAgent: info.UserAgent,
	})
	if err != nil {
		return nil, err
	}
	item := quotaRequestItemFromView(out)
	return &item, nil
}
