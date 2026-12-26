// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package orgs

import (
	"net/http"

	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/logic/orgs"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/types"
	"github.com/zeromicro/go-zero/rest/httpx"
)

func CreateOrgHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.CreateOrgReq
		if err := httpx.Parse(r, &req); err != nil {
			apperror.Write(w, r, apperror.ParseError(err))
			return
		}

		l := orgs.NewCreateOrgLogic(r.Context(), svcCtx)
		resp, err := l.CreateOrg(&req)
		if err != nil {
			apperror.Write(w, r, err)
		} else {
			httpx.OkJsonCtx(r.Context(), w, resp)
		}
	}
}
