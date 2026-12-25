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
	"sync"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/metering"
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
	ready    func(ctx context.Context) bool
}

// New builds the usage process with the system clock.
func New(c config.Config, db *sql.DB, rds *redis.Redis) *Process {
	return NewWithClock(c, db, rds, clock.System{})
}

// NewWithClock builds the usage process with an injectable clock (tests).
func NewWithClock(c config.Config, db *sql.DB, rds *redis.Redis, clk clock.Clock) *Process {
	obs := metering.ObserverFunc(func(s metering.Signal) {
		logMeteringSignal(s)
	})
	svc := &service{db: db, rds: rds, observer: obs}
	srv := rest.MustNewServer(c.RestConf)
	srv.AddRoutes([]rest.Route{
		{Method: http.MethodGet, Path: "/healthz", Handler: svc.healthz},
		{Method: http.MethodGet, Path: "/readyz", Handler: svc.readyz},
	})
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

func logMeteringSignal(s metering.Signal) {
	switch s.Kind {
	case metering.SignalDeadLetter, metering.SignalReconcileDiff, metering.SignalCatalogMismatch,
		metering.SignalSpooled, metering.SignalPGDirectFailed, metering.SignalReplayFailed,
		metering.SignalPayloadMismatch:
		logc.Errorw(context.Background(), "usage: metering alert",
			logc.Field("signal", string(s.Kind)),
			logc.Field("request_id", s.RequestID),
			logc.Field("project_id", s.ProjectID),
			logc.Field("detail", s.Detail),
			logc.Field("count", s.Count))
	}
}
