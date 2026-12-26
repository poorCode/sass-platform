// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package keys

import (
	"net/http"

	"github.com/poorCode/sass-platform/backend/console-api/internal/access"
	"github.com/poorCode/sass-platform/backend/console-api/internal/logic/keys"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/idempotency"
	"github.com/zeromicro/go-zero/rest/httpx"
)

// RotateKeyHandler accepts an optional Idempotency-Key header
// (docs/api/console-api.md §6, T-AUTH-09) and returns 201 with the new
// key's one-time plaintext secret.
func RotateKeyHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	core := func(w http.ResponseWriter, r *http.Request) {
		var req types.KeyIDReq
		if err := httpx.Parse(r, &req); err != nil {
			apperror.Write(w, r, apperror.ParseError(err))
			return
		}

		l := keys.NewRotateKeyLogic(r.Context(), svcCtx)
		resp, err := l.RotateKey(&req)
		if err != nil {
			apperror.Write(w, r, err)
		} else {
			// Rotation creates a new key: 201 (docs/api/console-api.md §5).
			httpx.WriteJsonCtx(r.Context(), w, http.StatusCreated, resp)
		}
	}
	return idempotency.Wrap(svcCtx.RDS, "POST /console/api/keys/:id/rotate", access.SessionOrgID, core)
}
