// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package usage

import (
	"net/http"

	"github.com/poorCode/sass-platform/backend/console-api/internal/logic/usage"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/zeromicro/go-zero/rest/httpx"
)

func GetUsageExportHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.ExportIDReq
		if err := httpx.Parse(r, &req); err != nil {
			apperror.Write(w, r, apperror.ParseError(err))
			return
		}

		l := usage.NewGetUsageExportLogic(r.Context(), svcCtx)
		resp, err := l.GetUsageExport(&req)
		if err != nil {
			apperror.Write(w, r, err)
		} else {
			httpx.OkJsonCtx(r.Context(), w, resp)
		}
	}
}
