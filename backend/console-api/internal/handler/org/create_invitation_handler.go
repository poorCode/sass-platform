// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package org

import (
	"net/http"

	"github.com/poorCode/sass-platform/backend/console-api/internal/access"
	"github.com/poorCode/sass-platform/backend/console-api/internal/logic/org"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/idempotency"
	"github.com/zeromicro/go-zero/rest/httpx"
)

// CreateInvitationHandler accepts an optional Idempotency-Key header
// (docs/api/console-api.md §6, T-AUTH-09) and returns 201 on create.
func CreateInvitationHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	core := func(w http.ResponseWriter, r *http.Request) {
		var req types.CreateInvitationReq
		if err := httpx.Parse(r, &req); err != nil {
			apperror.Write(w, r, apperror.ParseError(err))
			return
		}

		l := org.NewCreateInvitationLogic(r.Context(), svcCtx)
		resp, err := l.CreateInvitation(&req)
		if err != nil {
			apperror.Write(w, r, err)
		} else {
			// Creating an invitation is a create: 201 (docs/api/console-api.md §5).
			httpx.WriteJsonCtx(r.Context(), w, http.StatusCreated, resp)
		}
	}
	return idempotency.Wrap(svcCtx.RDS, "POST /console/api/invitations", access.SessionOrgID, core)
}
