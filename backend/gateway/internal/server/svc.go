package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"time"

	"github.com/poorCode/sass-platform/backend/gateway/internal/auth"
	"github.com/poorCode/sass-platform/backend/gateway/internal/catalog"
	"github.com/poorCode/sass-platform/backend/gateway/internal/config"
	"github.com/poorCode/sass-platform/backend/gateway/internal/httpmw"
	"github.com/poorCode/sass-platform/backend/gateway/internal/proxy"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/estimator"
	"github.com/poorCode/sass-platform/backend/internal/metering"
	"github.com/poorCode/sass-platform/backend/internal/metrics"
	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
	"github.com/poorCode/sass-platform/backend/internal/reqid"
	"github.com/zeromicro/go-zero/core/logc"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// service is the gateway's dependency bundle shared by the explicit route
// handlers and built once in NewWithClock.
type service struct {
	cfg       config.Config
	db        *sql.DB
	rds       *redis.Redis
	clk       clock.Clock
	auth      *auth.Authenticator
	catalog   *catalog.Snapshotter
	est       *estimator.Estimator
	limiter   *ratelimit.Limiter
	forwarder *proxy.Forwarder
	metering  metering.Enqueuer
	metrics   *metrics.Registry
}

func newService(c config.Config, db *sql.DB, rds *redis.Redis, clk clock.Clock) *service {
	if clk == nil {
		clk = clock.System{}
	}
	est := estimator.New()
	s := &service{
		cfg:     c,
		db:      db,
		rds:     rds,
		clk:     clk,
		metrics: metrics.Default(),
		est:     est,
	}
	s.auth = auth.New(db, rds, auth.Config{
		CacheTTL:     c.Auth.CacheTTL,
		NegativeTTL:  c.Auth.NegativeTTL,
		FallbackHook: s.metrics.AuthRedisFallback,
	}, clk)
	s.catalog = catalog.NewSnapshotter(db)
	s.forwarder = proxy.NewForwarder(c.Router, est)
	s.forwarder.SetObserver(s.metrics.RouterForward)
	s.metering = metering.NewRedisEnqueuer(rds, c.Metering.Stream, c.Metering.MaxLen)
	quotaSource := ratelimit.NewPGQuotaSource(db, rds, ratelimit.DefaultQuota(), 10*time.Second)
	s.limiter = ratelimit.New(rds, quotaSource, ratelimit.Config{})

	if db != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := s.catalog.Refresh(ctx); err != nil {
			logc.Errorw(ctx, "gateway: initial catalog snapshot load failed", logc.Field("error", err))
		}
	}
	return s
}

// clientRequestID validates the optional X-Client-Request-Id header (T-GW-01,
// v1-contract §4). On an invalid value it writes the 400 invalid_request
// envelope and returns ok false; on success it echoes the header and returns
// the validated value.
func (s *service) clientRequestID(w http.ResponseWriter, r *http.Request) (string, bool) {
	v, ok := httpmw.ClientRequestID(w, r)
	if !ok {
		apperror.Write(w, r, apperror.NewV1("invalid_request", "X-Client-Request-Id must be ASCII and at most 512 characters.").WithParam(reqid.HeaderClientRequestID))
		return "", false
	}
	return v, true
}

// authenticate runs the API-key auth step; on failure it writes the platform
// error envelope and returns ok false.
func (s *service) authenticate(w http.ResponseWriter, r *http.Request) (auth.Principal, bool) {
	p, appErr := s.auth.Authenticate(r.Context(), r.Header.Get("Authorization"))
	if appErr != nil {
		apperror.Write(w, r, appErr)
		return auth.Principal{}, false
	}
	return p, true
}

// writeJSON writes v as a JSON response with status.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
