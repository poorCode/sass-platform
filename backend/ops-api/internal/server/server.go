// Package server builds the ops-api HTTP server: the goctl-generated routes
// plus the global middleware chain (request ID, cookie jar, security headers,
// JSON-only content type). main and the HTTP integration tests share it.
package server

import (
	"database/sql"
	"net/http"

	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/httpmw"
	"github.com/poorCode/sass-platform/backend/internal/obslog"
	"github.com/poorCode/sass-platform/backend/internal/otelx"
	"github.com/poorCode/sass-platform/backend/internal/validate"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/config"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/handler"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/svc"
	"github.com/zeromicro/go-zero/core/stores/redis"
	"github.com/zeromicro/go-zero/rest"
	"github.com/zeromicro/go-zero/rest/httpx"
)

// Init registers the process-global go-zero hooks shared by main and tests:
// the unified error envelope (docs/architecture/ops-console.md §4.1) and the
// request validator enforcing validate:"..." tags.
func Init() {
	httpx.SetErrorHandlerCtx(apperror.Handler)
	httpx.SetValidator(validate.New())
}

// NotFoundHandler writes the platform 404 not_found envelope. go-zero
// dispatches this handler outside the global middleware chain, so RequestID,
// client info and the unified summary log are applied explicitly.
func NotFoundHandler() http.Handler {
	return handlerOutsideChain(func(w http.ResponseWriter, r *http.Request) {
		apperror.Write(w, r, apperror.NotFound())
	})
}

// NotAllowedHandler writes the platform 405 method_not_allowed envelope.
func NotAllowedHandler() http.Handler {
	return handlerOutsideChain(func(w http.ResponseWriter, r *http.Request) {
		apperror.Write(w, r, apperror.New("method_not_allowed", ""))
	})
}

// handlerOutsideChain wraps a 404/405 handler with RequestID + client info +
// obslog (the global middleware chain does not run for these).
func handlerOutsideChain(h http.HandlerFunc) http.Handler {
	// RequestID runs first so the summary log and the envelope see the id
	// (same ordering as the global middleware chain).
	wrapped := obslog.Wrap(obslog.ServiceOpsAPI, h)
	return httpmw.RequestID(wrapped.ServeHTTP)
}

// New builds the rest.Server with all routes registered but not yet started.
func New(c config.Config, db *sql.DB, rds *redis.Redis) *rest.Server {
	return NewWithClock(c, db, rds, clock.System{})
}

// NewWithClock builds the rest.Server with an injectable clock for tests.
func NewWithClock(c config.Config, db *sql.DB, rds *redis.Redis, clk clock.Clock) *rest.Server {
	Init()
	obslog.ApplyLogConf(&c.Log, obslog.ServiceOpsAPI)
	obslog.DisableNativeRequestLogging(&c.RestConf)
	server := rest.MustNewServer(c.RestConf,
		rest.WithNotFoundHandler(NotFoundHandler()),
		rest.WithNotAllowedHandler(NotAllowedHandler()),
	)
	ctx := svc.NewServiceContextWithClock(c, db, rds, clk)
	handler.RegisterHandlers(server, ctx)
	obslog.AddServiceFields(obslog.ServiceOpsAPI)
	otelx.InstallFromEnv(obslog.ServiceOpsAPI)

	// Global middleware, outermost first: request ID (before auth, on every
	// response), OTel server span (extracts incoming traceparent), request_id
	// span attribute, unified summary log + control-plane metrics, cookie jar
	// (for Set-Cookie queued by logic), security headers, JSON-only content
	// type. Route-group Auth/CSRF middleware are attached by the generated
	// routes.go.
	server.Use(httpmw.RequestID)
	server.Use(otelx.Middleware(obslog.ServiceOpsAPI))
	server.Use(otelx.RequestIDAttr())
	server.Use(ctx.LogMiddleware)
	server.Use(auth.CookieJarMiddleware)
	server.Use(httpmw.SecurityHeaders)
	server.Use(httpmw.RequireJSON)
	return server
}
