// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package quotarequests

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"

	"github.com/poorCode/sass-platform/backend/console-api/internal/logic/quotarequests"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/zeromicro/go-zero/rest/httpx"
	"github.com/zeromicro/go-zero/rest/pathvar"
)

// RejectQuotaRequestHandler rejects a pending Quota Request with an optional
// note (≤ 500 characters after trimming; docs/api/console-api.md §2.11). The
// body may be omitted/empty, `{ "note": null }`, or `{ "note": "..." }`; a
// non-string note is 400 validation_failed param note.
func RejectQuotaRequestHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		note, err := parseRejectQuotaRequestBody(r)
		if err != nil {
			apperror.Write(w, r, err)
			return
		}
		req := types.RejectQuotaRequestReq{ID: pathvar.Vars(r)["id"], Note: note}

		l := quotarequests.NewRejectQuotaRequestLogic(r.Context(), svcCtx)
		resp, err := l.RejectQuotaRequest(&req)
		if err != nil {
			apperror.Write(w, r, err)
		} else {
			httpx.OkJsonCtx(r.Context(), w, resp)
		}
	}
}

// parseRejectQuotaRequestBody reads the optional JSON body and returns the raw
// note string ("" when absent or null).
func parseRejectQuotaRequestBody(r *http.Request) (string, error) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return "", apperror.InvalidRequest("The request body is malformed.")
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return "", nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return "", apperror.InvalidRequest("The request body is malformed.")
	}
	value, ok := obj["note"]
	if !ok || len(value) == 0 || string(value) == "null" {
		return "", nil
	}
	var note string
	if err := json.Unmarshal(value, &note); err != nil {
		return "", apperror.ValidationFailed("note", "note must be a string")
	}
	return note, nil
}
