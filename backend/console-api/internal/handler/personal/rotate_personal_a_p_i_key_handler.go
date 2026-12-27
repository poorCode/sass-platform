// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package personal

import (
	"net/http"

	"github.com/poorCode/sass-platform/backend/console-api/internal/access"
	"github.com/poorCode/sass-platform/backend/console-api/internal/logic/personal"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/idempotency"
	"github.com/zeromicro/go-zero/rest/httpx"
)

// RotatePersonalAPIKeyHandler accepts an optional Idempotency-Key header
// (docs/api/console-api.md §6) and returns 200 with the new key's one-time
// plaintext secret. Rotation is a state-changing action on the existing key
// (not a create): the response status is 200 OK.
func RotatePersonalAPIKeyHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	core := func(w http.ResponseWriter, r *http.Request) {
		l := personal.NewRotatePersonalAPIKeyLogic(r.Context(), svcCtx)
		resp, err := l.RotatePersonalAPIKey()
		if err != nil {
			apperror.Write(w, r, err)
		} else {
			httpx.OkJsonCtx(r.Context(), w, resp)
		}
	}
	return idempotency.Wrap(svcCtx.RDS, "POST /console/api/personal/api-key/rotate", access.SessionScopeID, core)
}
