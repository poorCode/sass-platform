// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package svc

import (
	"database/sql"

	"github.com/poorCode/sass-platform/backend/console-api/internal/audit"
	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/callrecords"
	"github.com/poorCode/sass-platform/backend/console-api/internal/catalog"
	"github.com/poorCode/sass-platform/backend/console-api/internal/clienterrors"
	"github.com/poorCode/sass-platform/backend/console-api/internal/config"
	"github.com/poorCode/sass-platform/backend/console-api/internal/keys"
	"github.com/poorCode/sass-platform/backend/console-api/internal/middleware"
	"github.com/poorCode/sass-platform/backend/console-api/internal/org"
	"github.com/poorCode/sass-platform/backend/console-api/internal/personalkeys"
	"github.com/poorCode/sass-platform/backend/console-api/internal/personalquota"
	"github.com/poorCode/sass-platform/backend/console-api/internal/projects"
	"github.com/poorCode/sass-platform/backend/console-api/internal/quota"
	"github.com/poorCode/sass-platform/backend/console-api/internal/quotarequests"
	"github.com/poorCode/sass-platform/backend/console-api/internal/usage"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/httpmw"
	"github.com/poorCode/sass-platform/backend/internal/metrics"
	"github.com/poorCode/sass-platform/backend/internal/obslog"
	"github.com/zeromicro/go-zero/core/stores/redis"
	"github.com/zeromicro/go-zero/rest"
)

type ServiceContext struct {
	Config config.Config

	DB            *sql.DB
	RDS           *redis.Redis
	Auth          *auth.Service
	Org           *org.Service
	Projects      *projects.Service
	Keys          *keys.Service
	PersonalKeys  *personalkeys.Service
	PersonalQuota *personalquota.Service
	QuotaRequests *quotarequests.Service
	Quota         *quota.Service
	Catalog       *catalog.Service
	Audit         *audit.Service
	CallRecords   *callrecords.Service
	Usage         *usage.Service
	ClientErrors  *clienterrors.Service

	// Metrics is the process-wide Prometheus business metrics registry
	// (observability.md §3.4).
	Metrics *metrics.Registry

	// Middleware fields consumed by the goctl-generated routes.go
	// (rest.WithMiddlewares([]{serverCtx.AuthMiddleware, serverCtx.CSRFMiddleware, serverCtx.RBACMiddleware}, ...)).
	AuthMiddleware rest.Middleware
	CSRFMiddleware rest.Middleware
	RBACMiddleware rest.Middleware

	// LogMiddleware emits the one-per-request unified summary log (T-OBS-02)
	// and records the control-plane request counter.
	LogMiddleware rest.Middleware
}

func NewServiceContext(c config.Config, db *sql.DB, rds *redis.Redis) *ServiceContext {
	reg := metrics.Default()
	authSvc := auth.NewService(db, rds, clock.System{}, auth.Config{
		SessionSecret:         c.Auth.SessionSecret,
		IdleTTL:               c.Auth.IdleTTL,
		AbsoluteTTL:           c.Auth.AbsoluteTTL,
		LoginMaxFailures:      c.Auth.LoginMaxFailures,
		LoginWindow:           c.Auth.LoginWindow,
		ResetPasswordMaxPerIP: c.Auth.ResetPasswordMaxPerIP,
		LoginSuccessHook:      reg.LoginSuccess,
		LoginFailureHook:      reg.LoginFailure,
		SessionFallbackHook:   reg.SessionRedisFallback,
	})
	clientErrorsSvc := clienterrors.NewService(rds)
	clientErrorsSvc.OnAccepted = reg.ClientError
	personalQuotaDefault := config.EffectivePersonalQuotaMicro(c.PersonalQuota)
	orgSvc := org.NewService(db, rds, clock.System{}, org.Config{
		SiteOrigin:                c.Auth.SiteOrigin,
		DefaultPersonalQuotaMicro: personalQuotaDefault,
	})
	projectsSvc := projects.NewService(db, rds, clock.System{})
	keysSvc := keys.NewService(db, rds, clock.System{})
	personalKeysSvc := personalkeys.NewService(db, rds, clock.System{})
	personalQuotaSvc := personalquota.NewService(db, clock.System{}, personalquota.Config{DefaultMonthlyPTMicro: personalQuotaDefault})
	quotaRequestsSvc := quotarequests.NewService(db, rds, clock.System{}, quotarequests.Config{DefaultPersonalQuotaMicro: personalQuotaDefault})
	quotaSvc := quota.NewService(db, clock.System{})
	catalogSvc := catalog.NewService(db, clock.System{})
	auditSvc := audit.NewService(db)
	callRecordsSvc := callrecords.NewService(db, clock.System{})
	usageSvc := usage.NewService(db, clock.System{}, usage.Config{})
	// Recover pending/stale export jobs on startup so a restarted replica
	// picks up work left behind by a previous process (not only lazily on
	// the next export request).
	usageSvc.Start()
	ctx := &ServiceContext{
		Config:        c,
		DB:            db,
		RDS:           rds,
		Auth:          authSvc,
		Org:           orgSvc,
		Projects:      projectsSvc,
		Keys:          keysSvc,
		PersonalKeys:  personalKeysSvc,
		PersonalQuota: personalQuotaSvc,
		QuotaRequests: quotaRequestsSvc,
		Quota:         quotaSvc,
		Catalog:       catalogSvc,
		Audit:         auditSvc,
		CallRecords:   callRecordsSvc,
		Usage:         usageSvc,
		ClientErrors:  clientErrorsSvc,
		Metrics:       reg,
	}
	ctx.AuthMiddleware = middleware.NewAuthMiddleware(authSvc).Handle
	ctx.CSRFMiddleware = httpmw.CSRFConfig{SiteOrigin: c.Auth.SiteOrigin}.Handler
	ctx.RBACMiddleware = middleware.NewRBACMiddleware(db).Handle
	ctx.LogMiddleware = obslog.Middleware(obslog.ServiceConsoleAPI, obslog.WithOnFinish(func(sum obslog.Summary) {
		reg.ConsoleRequest(sum.Endpoint, sum.HTTPStatus)
	}))
	return ctx
}
