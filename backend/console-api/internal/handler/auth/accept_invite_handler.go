// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package auth

import (
	"net/http"

	sessionauth "github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/logic/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/zeromicro/go-zero/rest/httpx"
)

func AcceptInviteHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.AcceptInviteReq
		if err := httpx.Parse(r, &req); err != nil {
			httpx.ErrorCtx(r.Context(), w, apperror.ParseError(err))
			return
		}
		// An existing account must be logged in: carry the raw session cookie
		// in the request context so the logic can authenticate it.
		if c, cerr := r.Cookie(sessionauth.SessionCookieName); cerr == nil && c.Value != "" {
			r = r.WithContext(sessionauth.WithRawSessionCookie(r.Context(), c.Value))
		}

		l := auth.NewAcceptInviteLogic(r.Context(), svcCtx)
		resp, err := l.AcceptInvite(&req)
		if err != nil {
			httpx.ErrorCtx(r.Context(), w, err)
		} else {
			sessionauth.WriteCookies(w, r)
			httpx.OkJsonCtx(r.Context(), w, resp)
		}
	}
}
