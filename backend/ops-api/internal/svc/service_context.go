// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package svc

import (
	"database/sql"

	"github.com/poorCode/sass-platform/backend/internal/clock"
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

	// Middleware fields consumed by the goctl-generated routes.go
	// (rest.WithMiddlewares([]{serverCtx.AuthMiddleware, serverCtx.CSRFMiddleware}, ...)).
	AuthMiddleware rest.Middleware
	CSRFMiddleware rest.Middleware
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
	authSvc := auth.NewService(db, rds, clk, auth.Config{
		SessionSecret:    c.Auth.SessionSecret,
		IdleTTL:          c.Auth.IdleTTL,
		AbsoluteTTL:      c.Auth.AbsoluteTTL,
		LoginMaxFailures: c.Auth.LoginMaxFailures,
		LoginWindow:      c.Auth.LoginWindow,
	})
	opsSvc := ops.NewService(db, rds, clk, ops.Config{
		ConsoleBaseURL:   c.ConsoleBaseURL,
		RetireNoticeDays: c.RetireNoticeDays,
	})
	ctx := &ServiceContext{
		Config: c,
		DB:     db,
		RDS:    rds,
		Auth:   authSvc,
		Ops:    opsSvc,
	}
	ctx.AuthMiddleware = middleware.NewAuthMiddleware(authSvc).Handle
	ctx.CSRFMiddleware = middleware.NewCSRFMiddleware(c.Auth.SiteOrigin).Handle
	return ctx
}
