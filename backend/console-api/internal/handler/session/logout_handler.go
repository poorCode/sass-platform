// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package session

import (
	"net/http"

	sessionauth "github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/logic/session"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/zeromicro/go-zero/rest/httpx"
)

func LogoutHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		l := session.NewLogoutLogic(r.Context(), svcCtx)
		resp, err := l.Logout()
		if err != nil {
			apperror.Write(w, r, err)
		} else {
			sessionauth.WriteCookies(w, r)
			httpx.OkJsonCtx(r.Context(), w, resp)
		}
	}
}
