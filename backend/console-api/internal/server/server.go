// Package server builds the console-api HTTP server: the goctl-generated
// routes plus the global middleware chain (request ID, tracing, unified
// summary log, security headers, JSON-only content type). main and the HTTP
// integration tests share it.
package server

import (
	"database/sql"

	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/config"
	"github.com/poorCode/sass-platform/backend/console-api/internal/handler"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/httpmw"
	"github.com/poorCode/sass-platform/backend/internal/obslog"
	"github.com/poorCode/sass-platform/backend/internal/otelx"
	"github.com/poorCode/sass-platform/backend/internal/validate"
	"github.com/zeromicro/go-zero/core/stores/redis"
	"github.com/zeromicro/go-zero/rest"
	"github.com/zeromicro/go-zero/rest/httpx"
)

// Init registers the process-global go-zero hooks shared by main and tests:
// the unified error envelope (docs/api/console-api.md §1,
// docs/api/v1-contract.md §5) and the request validator enforcing
// validate:"..." tags (CLAUDE.md go-zero rule).
func Init() {
	httpx.SetErrorHandlerCtx(apperror.Handler)
	httpx.SetValidator(validate.New())
}

// New builds the rest.Server with all routes registered but not yet started.
func New(c config.Config, db *sql.DB, rds *redis.Redis) *rest.Server {
	Init()
	obslog.ApplyLogConf(&c.Log, obslog.ServiceConsoleAPI)
	obslog.DisableNativeRequestLogging(&c.RestConf)
	server := rest.MustNewServer(c.RestConf)
	ctx := svc.NewServiceContext(c, db, rds)
	handler.RegisterHandlers(server, ctx)
	obslog.AddServiceFields(obslog.ServiceConsoleAPI)
	otelx.InstallFromEnv(obslog.ServiceConsoleAPI)

	// Global middleware, outermost first: request ID (before auth, on every
	// response), OTel server span (extracts incoming traceparent), request_id
	// span attribute, unified summary log + control-plane metrics, cookie jar,
	// security headers, JSON-only content type. Route-group Auth/CSRF
	// middleware are attached by the generated routes.go.
	server.Use(httpmw.RequestID)
	server.Use(otelx.Middleware(obslog.ServiceConsoleAPI))
	server.Use(otelx.RequestIDAttr())
	server.Use(ctx.LogMiddleware)
	server.Use(auth.CookieJarMiddleware)
	server.Use(httpmw.SecurityHeaders)
	server.Use(httpmw.RequireJSON)
	return server
}
