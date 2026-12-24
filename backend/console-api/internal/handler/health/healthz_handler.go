// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package health

import (
	"net/http"

	"github.com/poorCode/sass-platform/backend/console-api/internal/logic/health"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/zeromicro/go-zero/rest/httpx"
)

func HealthzHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		l := health.NewHealthzLogic(r.Context(), svcCtx)
		resp, err := l.Healthz()
		if err != nil {
			httpx.ErrorCtx(r.Context(), w, err)
		} else {
			httpx.OkJsonCtx(r.Context(), w, resp)
		}
	}
}
