// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package personal

import (
	"net/http"

	"github.com/poorCode/sass-platform/backend/console-api/internal/access"
	"github.com/poorCode/sass-platform/backend/console-api/internal/logic/personal"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/idempotency"
	"github.com/poorCode/sass-platform/backend/internal/validate"
	"github.com/zeromicro/go-zero/rest/httpx"
)

// CreatePersonalQuotaRequestHandler accepts an optional Idempotency-Key header
// (docs/api/console-api.md §6) and returns 201 with the created Quota
// Request. requested_pt_micro must be an integer > 0 and reason a JSON string
// (docs/api/console-api.md §2.10); invalid values are 400 validation_failed
// with param requested_pt_micro | reason (validated via validate.Parse from
// the .api type tags; trimming and 1..500 length checks also run in the
// service).
func CreatePersonalQuotaRequestHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	core := func(w http.ResponseWriter, r *http.Request) {
		var req types.CreateQuotaRequestReq
		if err := validate.Parse(r, &req); err != nil {
			apperror.Write(w, r, err)
			return
		}

		l := personal.NewCreatePersonalQuotaRequestLogic(r.Context(), svcCtx)
		resp, err := l.CreatePersonalQuotaRequest(&req)
		if err != nil {
			apperror.Write(w, r, err)
		} else {
			// Creating a request is a create: 201 (docs/api/console-api.md §5).
			httpx.WriteJsonCtx(r.Context(), w, http.StatusCreated, resp)
		}
	}
	return idempotency.Wrap(svcCtx.RDS, "POST /console/api/personal/quota-requests", access.SessionScopeID, core)
}
