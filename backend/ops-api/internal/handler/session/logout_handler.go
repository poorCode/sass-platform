// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package session

import (
	"net/http"

	"github.com/poorCode/sass-platform/backend/internal/apperror"
	opsauth "github.com/poorCode/sass-platform/backend/ops-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/logic/session"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/svc"
	"github.com/zeromicro/go-zero/rest/httpx"
)

func LogoutHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		l := session.NewLogoutLogic(r.Context(), svcCtx)
		resp, err := l.Logout()
		if err != nil {
			apperror.Write(w, r, err)
		} else {
			opsauth.WriteCookies(w, r)
			httpx.OkJsonCtx(r.Context(), w, resp)
		}
	}
}
