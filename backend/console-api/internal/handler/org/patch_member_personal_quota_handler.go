// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package org

import (
	"net/http"

	"github.com/poorCode/sass-platform/backend/console-api/internal/logic/org"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/validate"
	"github.com/zeromicro/go-zero/rest/httpx"
)

// PatchMemberPersonalQuotaHandler parses PATCH /members/:id/personal-quota
// with strict validation of monthly_pt_micro: the body must be a JSON object
// whose monthly_pt_micro is an integer >= 0 (0 = 禁止调用). Missing,
// non-numeric, non-integer, null, negative or out-of-range values are 400
// validation_failed param monthly_pt_micro (docs/api/console-api.md §2.2).
// Parsing and validation use the shared validate.Parse (go-zero httpx.Parse +
// go-playground/validator tags on the .api request type, with encoding/json
// type-mismatch mapping to validation_failed param).
func PatchMemberPersonalQuotaHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.PatchMemberPersonalQuotaReq
		if err := validate.Parse(r, &req); err != nil {
			apperror.Write(w, r, err)
			return
		}

		l := org.NewPatchMemberPersonalQuotaLogic(r.Context(), svcCtx)
		resp, err := l.PatchMemberPersonalQuota(&req)
		if err != nil {
			apperror.Write(w, r, err)
		} else {
			httpx.OkJsonCtx(r.Context(), w, resp)
		}
	}
}
