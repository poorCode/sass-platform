// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package personal

import (
	"net/http"

	"github.com/poorCode/sass-platform/backend/console-api/internal/logic/personal"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/zeromicro/go-zero/rest/httpx"
)

// CancelPersonalQuotaRequestHandler cancels the session user's own pending
// Quota Request.
func CancelPersonalQuotaRequestHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.QuotaRequestIDReq
		if err := httpx.Parse(r, &req); err != nil {
			apperror.Write(w, r, apperror.ParseError(err))
			return
		}

		l := personal.NewCancelPersonalQuotaRequestLogic(r.Context(), svcCtx)
		resp, err := l.CancelPersonalQuotaRequest(&req)
		if err != nil {
			apperror.Write(w, r, err)
		} else {
			httpx.OkJsonCtx(r.Context(), w, resp)
		}
	}
}
