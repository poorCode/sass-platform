// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package keys

import (
	"context"

	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type CreateKeyLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewCreateKeyLogic(ctx context.Context, svcCtx *svc.ServiceContext) *CreateKeyLogic {
	return &CreateKeyLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *CreateKeyLogic) CreateKey(req *types.CreateKeyReq) (resp *types.APIKeySecretResp, err error) {
	// todo: add your logic here and delete this line

	return
}
