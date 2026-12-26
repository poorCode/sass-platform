// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package projects

import (
	"net/http"

	"github.com/poorCode/sass-platform/backend/console-api/internal/access"
	"github.com/poorCode/sass-platform/backend/console-api/internal/logic/projects"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/idempotency"
	"github.com/zeromicro/go-zero/rest/httpx"
)

// CreateProjectHandler accepts an optional Idempotency-Key header
// (docs/api/console-api.md §6, T-AUTH-09) and returns 201 on create.
func CreateProjectHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	core := func(w http.ResponseWriter, r *http.Request) {
		var req types.CreateProjectReq
		if err := httpx.Parse(r, &req); err != nil {
			apperror.Write(w, r, apperror.ParseError(err))
			return
		}

		l := projects.NewCreateProjectLogic(r.Context(), svcCtx)
		resp, err := l.CreateProject(&req)
		if err != nil {
			apperror.Write(w, r, err)
		} else {
			// Creating a project is a create: 201 (docs/api/console-api.md §5).
			httpx.WriteJsonCtx(r.Context(), w, http.StatusCreated, resp)
		}
	}
	return idempotency.Wrap(svcCtx.RDS, "POST /console/api/projects", access.SessionOrgID, core)
}
