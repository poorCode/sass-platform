// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package org

import (
	"encoding/json"
	"io"
	"net/http"
	"regexp"

	"github.com/poorCode/sass-platform/backend/console-api/internal/logic/org"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/zeromicro/go-zero/rest/httpx"
	"github.com/zeromicro/go-zero/rest/pathvar"
)

// PatchMemberPersonalQuotaHandler parses PATCH /members/:id/personal-quota
// with strict validation of monthly_pt_micro: the body must be a JSON object
// whose monthly_pt_micro is an integer >= 0 (0 = 禁止调用). Missing,
// non-numeric, non-integer, null, negative or out-of-range values are 400
// validation_failed param monthly_pt_micro (docs/api/console-api.md §2.2).
// The handler parses the body itself instead of httpx.Parse because
// httpx.Parse maps invalid integer tokens to 500/internal_error rather than
// the documented 400 envelope.
func PatchMemberPersonalQuotaHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		monthly, err := parseMonthlyPTMicro(r)
		if err != nil {
			apperror.Write(w, r, err)
			return
		}
		req := types.PatchMemberPersonalQuotaReq{
			ID:             pathvar.Vars(r)["id"],
			MonthlyPTMicro: monthly,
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

// jsonIntegerRe matches a JSON integer token: optional minus followed by digits.
var jsonIntegerRe = regexp.MustCompile(`^-?[0-9]+$`)

// parseMonthlyPTMicro reads the JSON request body and validates
// monthly_pt_micro is a present integer >= 0. It returns an *apperror.Error
// (400 validation_failed param monthly_pt_micro) for every invalid body.
func parseMonthlyPTMicro(r *http.Request) (int64, error) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return 0, apperror.InvalidRequest("The request body is malformed.")
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return 0, apperror.InvalidRequest("The request body is malformed.")
	}
	value, ok := obj["monthly_pt_micro"]
	if !ok || len(value) == 0 || string(value) == "null" {
		return 0, apperror.ValidationFailed("monthly_pt_micro", "monthly_pt_micro is required")
	}
	// Accept only a JSON integer token (digits, optional minus): strings,
	// booleans, objects, arrays, fractions and exponents are rejected.
	token := string(value)
	if !jsonIntegerRe.MatchString(token) {
		return 0, apperror.ValidationFailed("monthly_pt_micro", "monthly_pt_micro must be an integer")
	}
	var n int64
	if err := json.Unmarshal(value, &n); err != nil {
		return 0, apperror.ValidationFailed("monthly_pt_micro", "monthly_pt_micro must be an integer")
	}
	if n < 0 {
		return 0, apperror.ValidationFailed("monthly_pt_micro", "monthly_pt_micro must be greater than or equal to 0")
	}
	return n, nil
}
