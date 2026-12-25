// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package auth

import (
	"context"

	"github.com/poorCode/sass-platform/backend/console-api/internal/clienterrors"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
	"github.com/poorCode/sass-platform/backend/internal/httpmw"

	"github.com/zeromicro/go-zero/core/logx"
)

type ClientErrorsLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewClientErrorsLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ClientErrorsLogic {
	return &ClientErrorsLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// ClientErrors validates, rate-limits and logs a browser client-error report
// (no DB write, no PII).
func (l *ClientErrorsLogic) ClientErrors(req *types.ClientErrorReq) (resp *types.StatusResp, err error) {
	info := httpmw.ClientInfoFromContext(l.ctx)
	if _, err := l.svcCtx.ClientErrors.Submit(l.ctx, info.IP, clienterrors.Report{
		Route: req.Route, Message: req.Message, Stack: req.Stack,
		RequestID: req.RequestID, UserAgent: req.UserAgent,
	}); err != nil {
		return nil, err
	}
	return &types.StatusResp{Status: "ok"}, nil
}
