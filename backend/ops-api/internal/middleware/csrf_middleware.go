// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package middleware

import (
	"net/http"

	"github.com/poorCode/sass-platform/backend/internal/httpmw"
)

// CSRFMiddleware enforces the double check on writes (POST/PATCH/PUT/DELETE):
// X-CSRF-Token must equal the session-bound token derived from the ops session
// token hash, and Origin/Referer must match the configured site origin
// (ADR-0014, docs/architecture/ops-console.md §3.3). Failures are 403
// csrf_failed. Reads pass through.
type CSRFMiddleware struct {
	cfg httpmw.CSRFConfig
}

func NewCSRFMiddleware(siteOrigin string) *CSRFMiddleware {
	return &CSRFMiddleware{cfg: httpmw.CSRFConfig{SiteOrigin: siteOrigin}}
}

func (m *CSRFMiddleware) Handle(next http.HandlerFunc) http.HandlerFunc {
	return m.cfg.Handler(next)
}
