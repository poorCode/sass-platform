// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package quotarequests

import (
	"net/http"

	"github.com/poorCode/sass-platform/backend/console-api/internal/logic/quotarequests"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/zeromicro/go-zero/rest/httpx"
)

// ApproveQuotaRequestHandler approves a pending Quota Request and sets the
// member's Personal Quota to the requested value (Owner/Admin only).
func ApproveQuotaRequestHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.QuotaRequestIDReq
		if err := httpx.Parse(r, &req); err != nil {
			apperror.Write(w, r, apperror.ParseError(err))
			return
		}

		l := quotarequests.NewApproveQuotaRequestLogic(r.Context(), svcCtx)
		resp, err := l.ApproveQuotaRequest(&req)
		if err != nil {
			apperror.Write(w, r, err)
		} else {
			httpx.OkJsonCtx(r.Context(), w, resp)
		}
	}
}
