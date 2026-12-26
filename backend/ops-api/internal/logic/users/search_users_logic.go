// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package users

import (
	"context"

	"github.com/poorCode/sass-platform/backend/ops-api/internal/logic/view"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/types"

	"github.com/zeromicro/go-zero/core/logx"
)

type SearchUsersLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewSearchUsersLogic(ctx context.Context, svcCtx *svc.ServiceContext) *SearchUsersLogic {
	return &SearchUsersLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// SearchUsers looks up one tenant User by exact email.
func (l *SearchUsersLogic) SearchUsers(req *types.UserSearchQuery) (resp *types.UserItem, err error) {
	u, err := l.svcCtx.Ops.SearchUser(l.ctx, req.Email)
	if err != nil {
		return nil, err
	}
	item := view.UserItem(*u)
	return &item, nil
}
