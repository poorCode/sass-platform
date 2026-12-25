// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package usage

import (
	"net/http"

	"github.com/poorCode/sass-platform/backend/console-api/internal/logic/usage"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
	"github.com/zeromicro/go-zero/rest/httpx"
)

func CreateUsageExportHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.CreateExportReq
		if err := httpx.Parse(r, &req); err != nil {
			httpx.ErrorCtx(r.Context(), w, err)
			return
		}

		l := usage.NewCreateUsageExportLogic(r.Context(), svcCtx)
		resp, err := l.CreateUsageExport(&req)
		if err != nil {
			httpx.ErrorCtx(r.Context(), w, err)
		} else {
			httpx.OkJsonCtx(r.Context(), w, resp)
		}
	}
}
