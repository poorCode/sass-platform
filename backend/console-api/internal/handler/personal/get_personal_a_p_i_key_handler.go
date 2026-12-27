// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package personal

import (
	"net/http"

	"github.com/poorCode/sass-platform/backend/console-api/internal/logic/personal"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/zeromicro/go-zero/rest/httpx"
)

// GetPersonalAPIKeyHandler returns the caller's Personal API Key metadata
// (docs/api/console-api.md §2.9). It never returns the plaintext.
func GetPersonalAPIKeyHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		l := personal.NewGetPersonalAPIKeyLogic(r.Context(), svcCtx)
		resp, err := l.GetPersonalAPIKey()
		if err != nil {
			apperror.Write(w, r, err)
		} else {
			httpx.OkJsonCtx(r.Context(), w, resp)
		}
	}
}
