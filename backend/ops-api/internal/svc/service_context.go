// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package svc

import (
	"database/sql"

	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/httpmw"
	"github.com/poorCode/sass-platform/backend/internal/metrics"
	"github.com/poorCode/sass-platform/backend/internal/obslog"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/config"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/middleware"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/ops"
	"github.com/zeromicro/go-zero/core/stores/redis"
	"github.com/zeromicro/go-zero/rest"
)

type ServiceContext struct {
	Config config.Config

	DB  *sql.DB
	RDS *redis.Redis

	// Auth is the ops identity/session service (ops_users/ops_sessions).
	Auth *auth.Service
	// Ops is the ops business service (models, prices, orgs, quotas, users).
	Ops *ops.Service

	// Metrics is the process-wide Prometheus business metrics registry.
	Metrics *metrics.Registry

	// Middleware fields consumed by the goctl-generated routes.go
	// (rest.WithMiddlewares([]{serverCtx.AuthMiddleware, serverCtx.CSRFMiddleware}, ...)).
	AuthMiddleware rest.Middleware
	CSRFMiddleware rest.Middleware

	// LogMiddleware emits the one-per-request unified summary log (T-OBS-02).
	LogMiddleware rest.Middleware
}

// NewServiceContext builds the ops service context. clk is nil in production
// (System clock) and injectable in tests.
func NewServiceContext(c config.Config, db *sql.DB, rds *redis.Redis) *ServiceContext {
	return NewServiceContextWithClock(c, db, rds, clock.System{})
}

// NewServiceContextWithClock is NewServiceContext with an injectable clock
// (unit/integration tests use clock.Fake to exercise TTLs and the retire
// notice window without sleeping).
func NewServiceContextWithClock(c config.Config, db *sql.DB, rds *redis.Redis, clk clock.Clock) *ServiceContext {
	// Empty `${ENV}` placeholders in etc/ops-api.yaml decode to ""; fall back
	// to the documented local defaults so the service still starts.
	if c.Auth.SiteOrigin == "" {
		c.Auth.SiteOrigin = "http://localhost:3000"
	}
	if c.Auth.SessionSecret == "" {
		c.Auth.SessionSecret = "dev-ops-session-secret-change-me"
	}
	if c.ConsoleBaseURL == "" {
		c.ConsoleBaseURL = "http://localhost:3000"
	}
	reg := metrics.Default()
	authSvc := auth.NewService(db, rds, clk, auth.Config{
		SessionSecret:       c.Auth.SessionSecret,
		IdleTTL:             c.Auth.IdleTTL,
		AbsoluteTTL:         c.Auth.AbsoluteTTL,
		LoginMaxFailures:    c.Auth.LoginMaxFailures,
		LoginWindow:         c.Auth.LoginWindow,
		LoginSuccessHook:    reg.LoginSuccess,
		LoginFailureHook:    reg.LoginFailure,
		SessionFallbackHook: reg.SessionRedisFallback,
	})
	opsSvc := ops.NewService(db, rds, clk, ops.Config{
		ConsoleBaseURL:   c.ConsoleBaseURL,
		RetireNoticeDays: c.RetireNoticeDays,
	})
	ctx := &ServiceContext{
		Config:  c,
		DB:      db,
		RDS:     rds,
		Auth:    authSvc,
		Ops:     opsSvc,
		Metrics: reg,
	}
	ctx.AuthMiddleware = middleware.NewAuthMiddleware(authSvc).Handle
	ctx.CSRFMiddleware = httpmw.CSRFConfig{SiteOrigin: c.Auth.SiteOrigin}.Handler
	ctx.LogMiddleware = obslog.Middleware(obslog.ServiceOpsAPI, obslog.WithOnFinish(func(sum obslog.Summary) {
		reg.OpsRequest(sum.Endpoint, sum.HTTPStatus)
	}))
	return ctx
}
