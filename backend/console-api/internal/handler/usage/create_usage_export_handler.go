// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package usage

import (
	"net/http"

	"github.com/poorCode/sass-platform/backend/console-api/internal/access"
	"github.com/poorCode/sass-platform/backend/console-api/internal/logic/usage"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/idempotency"
	"github.com/zeromicro/go-zero/rest/httpx"
)

// CreateUsageExportHandler accepts an optional Idempotency-Key header
// (docs/api/console-api.md §6) and returns 201 on create.
func CreateUsageExportHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	core := func(w http.ResponseWriter, r *http.Request) {
		var req types.CreateExportReq
		if err := httpx.Parse(r, &req); err != nil {
			apperror.Write(w, r, apperror.ParseError(err))
			return
		}

		l := usage.NewCreateUsageExportLogic(r.Context(), svcCtx)
		resp, err := l.CreateUsageExport(&req)
		if err != nil {
			apperror.Write(w, r, err)
		} else {
			httpx.WriteJsonCtx(r.Context(), w, http.StatusCreated, resp)
		}
	}
	return idempotency.Wrap(svcCtx.RDS, "POST /console/api/usage/exports", access.SessionOrgID, core)
}
