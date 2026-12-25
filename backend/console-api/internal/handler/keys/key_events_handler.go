// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package keys

import (
	"net/http"

	"github.com/poorCode/sass-platform/backend/console-api/internal/logic/keys"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
	"github.com/zeromicro/go-zero/rest/httpx"
)

func KeyEventsHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.KeyEventsReq
		if err := httpx.Parse(r, &req); err != nil {
			httpx.ErrorCtx(r.Context(), w, err)
			return
		}

		l := keys.NewKeyEventsLogic(r.Context(), svcCtx)
		resp, err := l.KeyEvents(&req)
		if err != nil {
			httpx.ErrorCtx(r.Context(), w, err)
		} else {
			httpx.OkJsonCtx(r.Context(), w, resp)
		}
	}
}
