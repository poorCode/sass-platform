package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"time"

	"github.com/poorCode/sass-platform/backend/gateway/internal/auth"
	"github.com/poorCode/sass-platform/backend/gateway/internal/canary"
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
	canary    *canary.Forwarder
	metering  metering.Enqueuer
	metrics   *metrics.Registry
	drainer   *drainer
}

func newService(c config.Config, db *sql.DB, rds *redis.Redis, clk clock.Clock) *service {
	if clk == nil {
		clk = clock.System{}
	}
	est := estimator.New()
	defQuota := quotaFromConfig(c)
	personalQuota := config.EffectivePersonalQuotaMicro(c.PersonalQuota)
	snapCfg := catalog.Config{
		RefreshInterval:     c.Catalog.RefreshInterval,
		VersionPollInterval: c.Catalog.VersionPollInterval,
		DefaultQuota:        defQuota,
		Clock:               clk,
	}
	snap := catalog.NewSnapshotterWithConfig(db, rds, snapCfg)
	s := &service{
		cfg:     c,
		db:      db,
		rds:     rds,
		clk:     clk,
		metrics: metrics.Default(),
		est:     est,
		drainer: newDrainer(c.Graceful.DrainTimeout),
	}
	s.auth = auth.New(db, rds, auth.Config{
		CacheTTL:     c.Auth.CacheTTL,
		NegativeTTL:  c.Auth.NegativeTTL,
		FallbackHook: s.metrics.AuthRedisFallback,
	}, clk)
	s.catalog = snap
	// Per-Project canary hop (deployment.md §6.2): the stable gateway forwards
	// to gateway-canary when the authenticated project is in canary:projects.
	// A nil *redis.Redis must not become a non-nil interface, hence the guard.
	if rds != nil {
		s.canary = canary.New(c.Canary, rds)
	} else {
		s.canary = canary.New(c.Canary, nil)
	}
	s.forwarder = proxy.NewForwarder(c.Router, est)
	s.forwarder.SetObserver(func(instance, result string, latencyMs int) {
		s.metrics.RouterForward(instance, result, latencyMs)
		// Router per-instance breaker state (observability.md §3.2): a
		// breaker_open rejection marks the instance open (and counts it in
		// gateway_breaker_open_instances); the next passing request closes it.
		switch result {
		case "breaker_open":
			s.metrics.SetRouterBreakerState(instance, true)
		case "success":
			s.metrics.SetRouterBreakerState(instance, false)
		}
	})
	s.metering = metering.NewFallbackEnqueuer(metering.FallbackConfig{
		Primary:  metering.NewRedisEnqueuer(rds, c.Metering.Stream, c.Metering.MaxLen),
		DB:       db,
		SpoolDir: c.Metering.SpoolDir,
		Retries:  c.Metering.PGRetries,
		Observer: metering.ObserverFunc(func(sig metering.Signal) {
			observeMeteringSignal(sig)
			observeMeteringMetric(s.metrics, sig)
		}),
	})
	// The rate limiter reads per-project quotas and the default quota from
	// the in-process snapshot (ADR-0012): no PG round trip on the hot path,
	// and a missing snapshot fails with 503 service_unavailable.
	// Personal Quota (ADR-0023): the effective monthly quota per member is
	// read from PG with a short Redis cache (quota:personal:cfg:<org>:<user>),
	// invalidated by console-api after quota writes. A db-less gateway
	// (tests) has no personal keys; the source returns an error only when a
	// personal request is actually evaluated without a database.
	personalSource := ratelimit.NewPGPersonalQuotaSource(db, rds, personalQuota, c.PersonalQuota.CacheTTL)
	s.limiter = ratelimit.New(rds, snap, ratelimit.Config{
		DefaultQuota:              defQuota,
		DefaultPersonalQuotaMicro: personalQuota,
	},
		ratelimit.WithPersonalQuotaSource(personalSource),
		ratelimit.WithObserver(ratelimit.ObserverFunc(func(e ratelimit.Event) {
			// Fail-open is an availability-first degradation (ADR-0007): count
			// it so GatewayRateLimitFailOpen alerts when Redis is down.
			if e.Kind == ratelimit.EventFailOpen {
				s.metrics.RateLimitFailOpen()
			}
		})))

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
	// A configured default monthly quota of exactly 0 is a deliberate hard
	// stop (all requests quota_exceeded); only negative values fall back.
	if q.MonthlyTokenQuota < 0 {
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
		metering.ObserverFunc(func(sig metering.Signal) {
			observeMeteringSignal(sig)
			observeMeteringMetric(s.metrics, sig)
		}), nil)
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
			// The spool gauge is the live file count: refresh it after every
			// replay pass so it drops back to 0 once files are drained.
			s.metrics.SetSpoolFiles(metering.CountSpoolFiles(s.cfg.Metering.SpoolDir))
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
		writeV1Error(w, r, apperror.NewV1("invalid_request", "X-Client-Request-Id must be ASCII and at most 512 characters.").WithParam(reqid.HeaderClientRequestID))
		return "", false
	}
	return v, true
}

// authenticate runs the API-key auth step; on failure it writes the platform
// error envelope and returns ok false.
func (s *service) authenticate(w http.ResponseWriter, r *http.Request) (auth.Principal, bool) {
	p, appErr := s.auth.Authenticate(r.Context(), r.Header.Get("Authorization"))
	if appErr != nil {
		writeV1Error(w, r, appErr)
		return auth.Principal{}, false
	}
	return p, true
}

// maybeCanary forwards the original request to gateway-canary when the
// authenticated project is in the canary set (deployment.md §6.2). It returns
// true when the request was relayed (or the relay attempt was abandoned after
// writing a response) and the handler must stop; false means handle locally.
func (s *service) maybeCanary(w http.ResponseWriter, r *http.Request, projectID string) bool {
	if s.canary == nil || !s.canary.ShouldForward(r.Context(), r, projectID) {
		return false
	}
	return s.canary.Forward(w, r)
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

// observeMeteringMetric maps metering signals to the metering business
// metrics (observability.md §3.3): XADD failures, spool files, dead-letter
// length and the daily reconciliation difference.
func observeMeteringMetric(m *metrics.Registry, sig metering.Signal) {
	if m == nil {
		return
	}
	switch sig.Kind {
	case metering.SignalXAddFailed:
		m.AddXADDFailure()
	case metering.SignalSpooled:
		// Count is the live spool file count at the time of the write.
		m.SetSpoolFiles(int(sig.Count))
	case metering.SignalDeadLetter:
		m.SetDeadLetterLength(sig.Count)
	case metering.SignalReconcileDiff:
		m.SetDailyReconciliationDiff(sig.Ratio)
	}
}
