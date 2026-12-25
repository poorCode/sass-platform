// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package projects

import (
	"net/http"

	"github.com/poorCode/sass-platform/backend/console-api/internal/logic/projects"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
	"github.com/zeromicro/go-zero/rest/httpx"
)

func PatchProjectHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.PatchProjectReq
		if err := httpx.Parse(r, &req); err != nil {
			httpx.ErrorCtx(r.Context(), w, err)
			return
		}

		l := projects.NewPatchProjectLogic(r.Context(), svcCtx)
		resp, err := l.PatchProject(&req)
		if err != nil {
			httpx.ErrorCtx(r.Context(), w, err)
		} else {
			httpx.OkJsonCtx(r.Context(), w, resp)
		}
	}
}
