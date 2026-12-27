// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package personal

import (
	"encoding/json"
	"io"
	"net/http"
	"regexp"

	"github.com/poorCode/sass-platform/backend/console-api/internal/access"
	"github.com/poorCode/sass-platform/backend/console-api/internal/logic/personal"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/idempotency"
	"github.com/zeromicro/go-zero/rest/httpx"
)

// CreatePersonalQuotaRequestHandler accepts an optional Idempotency-Key header
// (docs/api/console-api.md §6) and returns 201 with the created Quota
// Request. requested_pt_micro must be a JSON integer token > 0 and reason a
// JSON string (docs/api/console-api.md §2.10); invalid values are 400
// validation_failed with param requested_pt_micro | reason.
func CreatePersonalQuotaRequestHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	core := func(w http.ResponseWriter, r *http.Request) {
		amount, reason, err := parseCreateQuotaRequestBody(r)
		if err != nil {
			apperror.Write(w, r, err)
			return
		}
		req := types.CreateQuotaRequestReq{RequestedPTMicro: amount, Reason: reason}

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

// jsonIntegerRe matches a JSON integer token: optional minus followed by digits.
var jsonIntegerRe = regexp.MustCompile(`^-?[0-9]+$`)

// parseCreateQuotaRequestBody reads the JSON body and validates
// requested_pt_micro is an integer > 0 (JSON integer token only: strings,
// floats, booleans, null and exponents are rejected) and reason is a JSON
// string. Trimming and the 1..500 length check happen in the service.
func parseCreateQuotaRequestBody(r *http.Request) (int64, string, error) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return 0, "", apperror.InvalidRequest("The request body is malformed.")
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return 0, "", apperror.InvalidRequest("The request body is malformed.")
	}
	value, ok := obj["requested_pt_micro"]
	if !ok || len(value) == 0 || string(value) == "null" {
		return 0, "", apperror.ValidationFailed("requested_pt_micro", "requested_pt_micro is required")
	}
	if !jsonIntegerRe.MatchString(string(value)) {
		return 0, "", apperror.ValidationFailed("requested_pt_micro", "requested_pt_micro must be an integer")
	}
	var n int64
	if err := json.Unmarshal(value, &n); err != nil {
		return 0, "", apperror.ValidationFailed("requested_pt_micro", "requested_pt_micro must be an integer")
	}
	if n <= 0 {
		return 0, "", apperror.ValidationFailed("requested_pt_micro", "requested_pt_micro must be greater than 0")
	}
	reasonRaw, ok := obj["reason"]
	if !ok || len(reasonRaw) == 0 || string(reasonRaw) == "null" {
		return 0, "", apperror.ValidationFailed("reason", "reason is required")
	}
	var reason string
	if err := json.Unmarshal(reasonRaw, &reason); err != nil {
		return 0, "", apperror.ValidationFailed("reason", "reason must be a string")
	}
	return n, reason, nil
}
