// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package quotarequests

import (
	"net/http"

	"github.com/poorCode/sass-platform/backend/console-api/internal/logic/quotarequests"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/validate"
	"github.com/zeromicro/go-zero/rest/httpx"
)

// RejectQuotaRequestHandler rejects a pending Quota Request with an optional
// note (≤ 500 characters; docs/api/console-api.md §2.11). The body may be
// omitted/empty, `{ "note": null }`, or `{ "note": "..." }`; a non-string or
// over-long note is 400 validation_failed param note (validated via
// validate.Parse from the .api type tags; trimming runs in the service).
func RejectQuotaRequestHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.RejectQuotaRequestReq
		if err := validate.Parse(r, &req); err != nil {
			apperror.Write(w, r, err)
			return
		}

		l := quotarequests.NewRejectQuotaRequestLogic(r.Context(), svcCtx)
		resp, err := l.RejectQuotaRequest(&req)
		if err != nil {
			apperror.Write(w, r, err)
		} else {
			httpx.OkJsonCtx(r.Context(), w, resp)
		}
	}
}
