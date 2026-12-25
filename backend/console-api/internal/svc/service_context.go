// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package svc

import (
	"database/sql"

	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/config"
	"github.com/poorCode/sass-platform/backend/console-api/internal/middleware"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/zeromicro/go-zero/core/stores/redis"
	"github.com/zeromicro/go-zero/rest"
)

type ServiceContext struct {
	Config config.Config

	DB   *sql.DB
	RDS  *redis.Redis
	Auth *auth.Service

	// Middleware fields consumed by the goctl-generated routes.go
	// (rest.WithMiddlewares([]{serverCtx.AuthMiddleware, serverCtx.CSRFMiddleware}, ...)).
	AuthMiddleware rest.Middleware
	CSRFMiddleware rest.Middleware
}

func NewServiceContext(c config.Config, db *sql.DB, rds *redis.Redis) *ServiceContext {
	authSvc := auth.NewService(db, rds, clock.System{}, auth.Config{
		SiteOrigin:            c.Auth.SiteOrigin,
		SessionSecret:         c.Auth.SessionSecret,
		CookieSecure:          c.Auth.CookieSecure,
		IdleTTL:               c.Auth.IdleTTL,
		AbsoluteTTL:           c.Auth.AbsoluteTTL,
		LoginMaxFailures:      c.Auth.LoginMaxFailures,
		LoginWindow:           c.Auth.LoginWindow,
		ResetPasswordMaxPerIP: c.Auth.ResetPasswordMaxPerIP,
	})
	ctx := &ServiceContext{
		Config: c,
		DB:     db,
		RDS:    rds,
		Auth:   authSvc,
	}
	ctx.AuthMiddleware = middleware.NewAuthMiddleware(authSvc).Handle
	ctx.CSRFMiddleware = middleware.NewCSRFMiddleware(c.Auth.SiteOrigin).Handle
	return ctx
}
