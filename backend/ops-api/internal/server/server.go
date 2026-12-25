// Package server builds the ops-api HTTP server: the goctl-generated routes
// plus the global middleware chain (request ID, cookie jar, security headers,
// JSON-only content type). main and the HTTP integration tests share it.
package server

import (
	"database/sql"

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

// New builds the rest.Server with all routes registered but not yet started.
func New(c config.Config, db *sql.DB, rds *redis.Redis) *rest.Server {
	return NewWithClock(c, db, rds, clock.System{})
}

// NewWithClock builds the rest.Server with an injectable clock for tests.
func NewWithClock(c config.Config, db *sql.DB, rds *redis.Redis, clk clock.Clock) *rest.Server {
	Init()
	obslog.ApplyLogConf(&c.Log, obslog.ServiceOpsAPI)
	obslog.DisableNativeRequestLogging(&c.RestConf)
	server := rest.MustNewServer(c.RestConf)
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
