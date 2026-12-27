// Package server builds the usage deployment unit's process: a go-zero
// rest.Server exposing only /healthz and /readyz (the deployment unit has no
// public ingress; deployment.md §2.1) plus the lifecycle methods that start
// the metering consumer and the daily scheduled jobs.
//
// main (usage.go) and the integration tests share New/NewWithClock.
package server

import (
	"context"
	"database/sql"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/httpmw"
	"github.com/poorCode/sass-platform/backend/internal/metering"
	"github.com/poorCode/sass-platform/backend/internal/metrics"
	"github.com/poorCode/sass-platform/backend/internal/obslog"
	"github.com/poorCode/sass-platform/backend/internal/otelx"
	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
	"github.com/poorCode/sass-platform/backend/usage/internal/config"
	"github.com/poorCode/sass-platform/backend/usage/internal/consumer"
	"github.com/poorCode/sass-platform/backend/usage/internal/jobs"
	"github.com/zeromicro/go-zero/core/logc"
	"github.com/zeromicro/go-zero/core/stores/redis"
	"github.com/zeromicro/go-zero/rest"
)

// Process is the usage deployment unit: its HTTP server plus the background
// consumer and daily job runner.
type Process struct {
	Server   *rest.Server
	Consumer *consumer.Consumer
	Jobs     *jobs.Runner

	svc  *service
	once sync.Once
	wg   sync.WaitGroup
	stop context.CancelFunc
}

type service struct {
	db       *sql.DB
	rds      *redis.Redis
	observer metering.Observer
	metrics  *metrics.Registry
	stream   string
	dead     string
	group    string
	spoolDir string
	ready    func(ctx context.Context) bool
}

// New builds the usage process with the system clock.
func New(c config.Config, db *sql.DB, rds *redis.Redis) *Process {
	return NewWithClock(c, db, rds, clock.System{})
}

// NewWithClock builds the usage process with an injectable clock (tests).
func NewWithClock(c config.Config, db *sql.DB, rds *redis.Redis, clk clock.Clock) *Process {
	obslog.ApplyLogConf(&c.Log, obslog.ServiceUsage)
	obslog.DisableNativeRequestLogging(&c.RestConf)
	reg := metrics.Default()
	obs := metering.ObserverFunc(func(s metering.Signal) {
		logMeteringSignal(s)
		observeMeteringMetric(reg, s)
	})
	svc := &service{
		db:       db,
		rds:      rds,
		observer: obs,
		metrics:  reg,
		stream:   c.Consumer.Stream,
		dead:     c.Consumer.DeadLetter,
		group:    c.Consumer.Group,
	}
	srv := rest.MustNewServer(c.RestConf)
	srv.Use(httpmw.RequestID)
	srv.Use(otelx.Middleware(obslog.ServiceUsage))
	srv.Use(otelx.RequestIDAttr())
	// usage is not the control plane: its /healthz + /readyz probes must not
	// pollute console_api_requests_total (observability.md §3.3/§3.4);
	// go-zero DevServer native HTTP metrics cover its own port.
	srv.Use(obslog.Middleware(obslog.ServiceUsage))
	srv.AddRoutes([]rest.Route{
		{Method: http.MethodGet, Path: "/healthz", Handler: svc.healthz},
		{Method: http.MethodGet, Path: "/readyz", Handler: svc.readyz},
	})
	obslog.AddServiceFields(obslog.ServiceUsage)
	otelx.InstallFromEnv(obslog.ServiceUsage)
	cons := consumer.New(db, rds, consumer.Config{
		Stream:        c.Consumer.Stream,
		DeadLetter:    c.Consumer.DeadLetter,
		Group:         c.Consumer.Group,
		ConsumerName:  c.Consumer.ConsumerName,
		BatchSize:     c.Consumer.BatchSize,
		MaxRetries:    c.Consumer.MaxRetries,
		ClaimMinIdle:  c.Consumer.ClaimMinIdle,
		ClaimInterval: c.Consumer.ClaimInterval,
		Block:         c.Consumer.Block,
		Observer:      obs,
	})
	runner := jobs.New(db, rds, jobs.Config{
		Clock:               clk,
		LookbackDays:        c.Jobs.LookbackDays,
		ProbeEndpoints:      c.Jobs.ProbeEndpoints,
		ProbeToken:          c.Jobs.ProbeToken,
		ProbeTokenHeader:    c.Jobs.ProbeTokenHeader,
		ProbeTimeout:        c.Jobs.ProbeTimeout,
		ReconcileProjectIDs: c.Jobs.ReconcileProjectIDs,
		ReconcilePersonal:   parsePersonalMembers(c.Jobs.ReconcilePersonal),
		Observer:            obs,
		Interval:            c.Jobs.Interval,
	})
	return &Process{Server: srv, Consumer: cons, Jobs: runner, svc: svc}
}

func (s *service) healthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"status":"ok"}` + "\n"))
}

// readyz reports readiness: PostgreSQL and Redis are reachable.
func (s *service) readyz(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	// Refresh infrastructure availability + pool metrics and the metering
	// gauges (stream length, consumer lag, dead-letter length).
	s.metrics.RecordInfraHealth(ctx, s.db, s.rds)
	s.refreshMeteringGauges(ctx)
	if s.db != nil {
		if err := s.db.PingContext(ctx); err != nil {
			writeUnavailable(w)
			return
		}
	}
	if s.rds != nil && !s.rds.PingCtx(ctx) {
		writeUnavailable(w)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"status":"ok"}` + "\n"))
}

func writeUnavailable(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = w.Write([]byte(`{"error":{"message":"Service is temporarily unavailable.","type":"service_unavailable_error","param":null,"code":"service_unavailable"}}` + "\n"))
}

// StartBackground starts the metering consumer loop and the daily job runner
// in goroutines; call Stop to shut them down. It is a no-op when db or rds is
// nil (HTTP-only tests).
func (p *Process) StartBackground(parent context.Context) {
	p.once.Do(func() {
		if p.svc.db == nil || p.svc.rds == nil {
			return
		}
		ctx, cancel := context.WithCancel(parent)
		p.stop = cancel
		p.wg.Add(2)
		go func() {
			defer p.wg.Done()
			if err := p.Consumer.Run(ctx); err != nil && ctx.Err() == nil {
				logc.Errorw(ctx, "usage: consumer stopped", logc.Field("error", err))
			}
		}()
		go func() {
			defer p.wg.Done()
			if err := p.Jobs.Run(ctx); err != nil && ctx.Err() == nil {
				logc.Errorw(ctx, "usage: jobs stopped", logc.Field("error", err))
			}
		}()
	})
}

// Stop cancels the background loops, waits for them and closes the consumer's
// blocking connection node.
func (p *Process) Stop() {
	if p.stop != nil {
		p.stop()
	}
	done := make(chan struct{})
	go func() {
		p.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
	p.Consumer.Close()
}

// parsePersonalMembers parses the "org_id:user_id" member filter for the
// personal quota reconciliation job (empty/invalid entries are ignored).
func parsePersonalMembers(items []string) []ratelimit.PersonalMember {
	var out []ratelimit.PersonalMember
	for _, it := range items {
		org, user, ok := strings.Cut(it, ":")
		if !ok || org == "" || user == "" {
			continue
		}
		out = append(out, ratelimit.PersonalMember{OrgID: org, UserID: user})
	}
	return out
}

func logMeteringSignal(s metering.Signal) {
	switch s.Kind {
	case metering.SignalDeadLetter, metering.SignalReconcileDiff, metering.SignalCatalogMismatch,
		metering.SignalSpooled, metering.SignalPGDirectFailed, metering.SignalReplayFailed,
		metering.SignalPayloadMismatch:
		logc.Errorw(context.Background(), "usage: metering alert",
			logc.Field("signal", string(s.Kind)),
			logc.Field("request_id", s.RequestID),
			logc.Field("project_id", s.ProjectID),
			logc.Field("org_id", s.OrgID),
			logc.Field("user_id", s.UserID),
			logc.Field("detail", s.Detail),
			logc.Field("count", s.Count))
	}
}

// refreshMeteringGauges reads the metering stream length, the consumer group
// pending count (lag) and the dead-letter stream length from Redis
// (observability.md §3.3). Redis errors are ignored (readiness reports them).
func (s *service) refreshMeteringGauges(ctx context.Context) {
	if s.rds == nil {
		return
	}
	if v, err := s.rds.DoCtx(ctx, "XLEN", s.stream); err == nil {
		if n, ok := v.(int64); ok {
			s.metrics.SetMeteringStreamLength(n)
		}
	}
	if s.group != "" && s.stream != "" {
		if v, err := s.rds.DoCtx(ctx, "XPENDING", s.stream, s.group); err == nil {
			if n, ok := pendingCount(v); ok {
				s.metrics.SetConsumerLag(n)
			}
		}
	}
	if s.dead != "" {
		if v, err := s.rds.DoCtx(ctx, "XLEN", s.dead); err == nil {
			if n, ok := v.(int64); ok {
				s.metrics.SetDeadLetterLength(n)
			}
		}
	}
}

// pendingCount unwraps the XPENDING <stream> <group> summary reply:
// [pending, min-id, max-id, [[consumer, count], ...]]. go-zero returns the
// count as int64 or string depending on the reply parser; both are accepted.
func pendingCount(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case int:
		return int64(n), true
	case string:
		i, err := strconv.ParseInt(n, 10, 64)
		return i, err == nil
	case []byte:
		i, err := strconv.ParseInt(string(n), 10, 64)
		return i, err == nil
	case []any:
		if len(n) == 0 {
			return 0, false
		}
		return pendingCount(n[0])
	}
	return 0, false
}

// observeMeteringMetric maps metering signals to the metering business
// metrics (observability.md §3.3): XADD failures, spool files, dead letters
// and the daily reconciliation difference.
func observeMeteringMetric(m *metrics.Registry, sig metering.Signal) {
	if m == nil {
		return
	}
	switch sig.Kind {
	case metering.SignalXAddFailed:
		m.AddXADDFailure()
	case metering.SignalDeadLetter:
		m.SetDeadLetterLength(sig.Count)
	case metering.SignalReconcileDiff:
		// The gauge is a ratio (|diff| / usage_events tokens); the alert
		// compares it with 0.001 (0.1%, observability.md §4).
		m.SetDailyReconciliationDiff(sig.Ratio)
	}
}
