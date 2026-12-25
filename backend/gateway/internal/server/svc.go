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
	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
	"github.com/poorCode/sass-platform/backend/internal/reqid"
	"github.com/zeromicro/go-zero/core/logc"
	"github.com/zeromicro/go-zero/core/proc"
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
	drainer   *drainer
}

func newService(c config.Config, db *sql.DB, rds *redis.Redis, clk clock.Clock) *service {
	if clk == nil {
		clk = clock.System{}
	}
	est := estimator.New()
	defQuota := quotaFromConfig(c)
	snapCfg := catalog.Config{
		RefreshInterval:     c.Catalog.RefreshInterval,
		VersionPollInterval: c.Catalog.VersionPollInterval,
		DefaultQuota:        defQuota,
	}
	snap := catalog.NewSnapshotterWithConfig(db, rds, snapCfg)
	s := &service{
		cfg:       c,
		db:        db,
		rds:       rds,
		clk:       clk,
		auth:      auth.New(db, rds, auth.Config{CacheTTL: c.Auth.CacheTTL, NegativeTTL: c.Auth.NegativeTTL}, clk),
		catalog:   snap,
		est:       est,
		forwarder: proxy.NewForwarder(c.Router, est),
		metering: metering.NewFallbackEnqueuer(metering.FallbackConfig{
			Primary:  metering.NewRedisEnqueuer(rds, c.Metering.Stream, c.Metering.MaxLen),
			DB:       db,
			SpoolDir: c.Metering.SpoolDir,
			Retries:  c.Metering.PGRetries,
			Observer: metering.ObserverFunc(observeMeteringSignal),
		}),
		drainer: newDrainer(c.Graceful.DrainTimeout),
	}
	// The rate limiter reads per-project quotas and the default quota from
	// the in-process snapshot (ADR-0012): no PG round trip on the hot path,
	// and a missing snapshot fails with 503 service_unavailable.
	s.limiter = ratelimit.New(rds, snap, ratelimit.Config{DefaultQuota: defQuota})

	if db != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := snap.Bootstrap(ctx); err != nil {
			logc.Errorw(ctx, "gateway: initial catalog snapshot load failed", logc.Field("error", err))
		}
		snap.Start()
	}
	if db != nil && c.Metering.SpoolDir != "" && c.Metering.ReplayInterval > 0 {
		s.startSpoolReplay()
	}
	return s
}

// quotaFromConfig returns the configured platform default quota with zero
// fields filled from ratelimit.DefaultQuota().
func quotaFromConfig(c config.Config) ratelimit.Quota {
	def := ratelimit.DefaultQuota()
	q := ratelimit.Quota{
		RPM:               c.DefaultQuota.RPM,
		TPM:               c.DefaultQuota.TPM,
		Concurrency:       c.DefaultQuota.Concurrency,
		MonthlyTokenQuota: c.DefaultQuota.MonthlyTokenQuota,
	}
	if q.RPM <= 0 {
		q.RPM = def.RPM
	}
	if q.TPM <= 0 {
		q.TPM = def.TPM
	}
	if q.Concurrency <= 0 {
		q.Concurrency = def.Concurrency
	}
	if q.MonthlyTokenQuota <= 0 {
		q.MonthlyTokenQuota = def.MonthlyTokenQuota
	}
	return q
}

// startSpoolReplay runs the spool compensation task (ADR-0011): periodically
// replay local spool files into PG (idempotent by request_id) and remove each
// file after success. Stopped on process shutdown.
func (s *service) startSpoolReplay() {
	ctx, cancel := context.WithCancel(context.Background())
	proc.AddShutdownListener(cancel)
	replayer := metering.NewSpoolReplayer(
		s.db, s.cfg.Metering.SpoolDir,
		metering.ObserverFunc(observeMeteringSignal), nil)
	go func() {
		replay := func() {
			rctx, rcancel := context.WithTimeout(ctx, 30*time.Second)
			defer rcancel()
			rep, err := replayer.Replay(rctx)
			if err != nil || rep.Replayed > 0 || rep.Duplicate > 0 {
				logc.Infow(ctx, "gateway: metering spool replay",
					logc.Field("replayed", rep.Replayed),
					logc.Field("duplicate", rep.Duplicate),
					logc.Field("failed", rep.Failed),
					logc.Field("error", err))
			}
			if rep.Replayed > 0 {
				observeMeteringSignal(metering.Signal{Kind: metering.SignalReplayed, Count: int64(rep.Replayed)})
			}
		}
		replay()
		t := time.NewTicker(s.cfg.Metering.ReplayInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				replay()
			}
		}
	}()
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

// observeMeteringSignal maps metering fallback/duplicate signals to structured
// logs (the alerting hook; IMP-17 maps Observer signals to Prometheus
// counters and alerts).
func observeMeteringSignal(s metering.Signal) {
	if s.Kind == metering.SignalSpooled || s.Kind == metering.SignalPGDirectFailed || s.Kind == metering.SignalXAddFailed {
		logc.Errorw(context.Background(), "gateway: metering fallback engaged",
			logc.Field("signal", string(s.Kind)),
			logc.Field("request_id", s.RequestID),
			logc.Field("detail", s.Detail))
	}
}
