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

type CreatePersonalQuotaRequestLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewCreatePersonalQuotaRequestLogic(ctx context.Context, svcCtx *svc.ServiceContext) *CreatePersonalQuotaRequestLogic {
	return &CreatePersonalQuotaRequestLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// CreatePersonalQuotaRequest submits a Quota Request for the session user
// (any active role, own request only; 409 conflict when a pending request
// already exists).
func (l *CreatePersonalQuotaRequestLogic) CreatePersonalQuotaRequest(req *types.CreateQuotaRequestReq) (resp *types.QuotaRequestItem, err error) {
	info := httpmw.ClientInfoFromContext(l.ctx)
	out, err := l.svcCtx.QuotaRequests.Create(l.ctx, sessionauth.SessionFromContext(l.ctx), quotarequests.Input{
		RequestedPTMicro: req.RequestedPTMicro, Reason: req.Reason,
		IP: info.IP, UserAgent: info.UserAgent,
	})
	if err != nil {
		return nil, err
	}
	item := quotaRequestItemFromView(out)
	return &item, nil
}
