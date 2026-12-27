// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package models

import (
	"net/http"

	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/validate"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/logic/models"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/types"
	"github.com/zeromicro/go-zero/rest/httpx"
)

func CreateModelHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.CreateModelReq
		if err := validate.Parse(r, &req); err != nil {
			apperror.Write(w, r, err)
			return
		}

		l := models.NewCreateModelLogic(r.Context(), svcCtx)
		resp, err := l.CreateModel(&req)
		if err != nil {
			apperror.Write(w, r, err)
		} else {
			httpx.OkJsonCtx(r.Context(), w, resp)
		}
	}
}
