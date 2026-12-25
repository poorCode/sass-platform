// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package org

import (
	"net/http"

	"github.com/poorCode/sass-platform/backend/console-api/internal/logic/org"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/zeromicro/go-zero/rest/httpx"
)

func LeaveOrgHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		l := org.NewLeaveOrgLogic(r.Context(), svcCtx)
		resp, err := l.LeaveOrg()
		if err != nil {
			apperror.Write(w, r, err)
		} else {
			httpx.OkJsonCtx(r.Context(), w, resp)
		}
	}
}
