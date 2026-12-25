// Package server builds the gateway HTTP server: the explicit /v1 routes
// (POST /v1/chat/completions, POST /v1/embeddings, GET /v1/models,
// GET /v1/models/:id), the health probes and the global middleware chain
// (docs/architecture/data-plane-gateway.md §1-§2). main and the HTTP
// integration tests share it.
package server

import (
	"database/sql"
	"net/http"

	"github.com/poorCode/sass-platform/backend/gateway/internal/config"
	"github.com/poorCode/sass-platform/backend/gateway/internal/httpmw"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/validate"
	"github.com/zeromicro/go-zero/core/proc"
	"github.com/zeromicro/go-zero/core/stores/redis"
	"github.com/zeromicro/go-zero/rest"
	"github.com/zeromicro/go-zero/rest/httpx"
)

// Init registers the process-global go-zero hooks shared by main and tests:
// the unified /v1 error envelope (docs/api/v1-contract.md §5) and the request
// validator enforcing validate:"..." tags.
func Init() {
	httpx.SetErrorHandlerCtx(apperror.Handler)
	httpx.SetValidator(validate.New())
}

// NotFoundHandler writes the platform 404 not_found envelope. It is wrapped
// with RequestID because go-zero dispatches the not-found handler outside the
// global middleware chain.
func NotFoundHandler() http.Handler {
	return httpmw.WithRequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apperror.Write(w, r, apperror.NotFound())
	}))
}

// NotAllowedHandler writes the platform 405 method_not_allowed envelope.
func NotAllowedHandler() http.Handler {
	return httpmw.WithRequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apperror.Write(w, r, apperror.NewV1("method_not_allowed", ""))
	}))
}

// New builds the rest.Server with all routes registered but not yet started.
func New(c config.Config, db *sql.DB, rds *redis.Redis) *rest.Server {
	return NewWithClock(c, db, rds, clock.System{})
}

// NewWithClock builds the rest.Server with an injectable clock for tests.
func NewWithClock(c config.Config, db *sql.DB, rds *redis.Redis, clk clock.Clock) *rest.Server {
	Init()
	svc := newService(c, db, rds, clk)
	srv := rest.MustNewServer(c.RestConf,
		rest.WithNotFoundHandler(NotFoundHandler()),
		rest.WithNotAllowedHandler(NotAllowedHandler()),
	)

	// RequestID is outermost: generated before auth and written on every
	// response including 401/429/5xx and streamed responses
	// (docs/api/v1-contract.md §4).
	srv.Use(httpmw.RequestID)
	srv.AddRoutes(svc.routes())

	// Graceful shutdown (data-plane-gateway §8, T-GW-11): wrap-up stops
	// accepting new traffic (new /v1 requests and /readyz → 503); the shutdown
	// listener drains in-flight requests, force-cancels streams still running
	// after Graceful.DrainTimeout (they record interrupted metering), then
	// stops the snapshot refresh loop.
	proc.AddWrapUpListener(func() { svc.drainer.begin() })
	proc.AddShutdownListener(func() {
		svc.drainer.waitForStreams()
		svc.shutdown()
	})
	return srv
}

// shutdown stops background loops. It is called by the shutdown listener.
func (s *service) shutdown() {
	s.catalog.Stop()
}

// routes are the gateway's explicit per-route handlers
// (docs/architecture/data-plane-gateway.md §1; no goctl .api here).
func (s *service) routes() []rest.Route {
	return []rest.Route{
		{Method: http.MethodGet, Path: "/healthz", Handler: s.handleHealthz},
		{Method: http.MethodGet, Path: "/readyz", Handler: s.handleReadyz},
		{Method: http.MethodGet, Path: "/v1/models", Handler: s.handleModels},
		{Method: http.MethodGet, Path: "/v1/models/:id", Handler: s.handleModel},
		{Method: http.MethodPost, Path: "/v1/chat/completions", Handler: s.handleChatCompletions},
		{Method: http.MethodPost, Path: "/v1/embeddings", Handler: s.handleEmbeddings},
	}
}

// handleHealthz is the liveness probe: the process is up
// (data-plane-gateway §8).
func (s *service) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"status":"ok"}` + "\n"))
}

// handleReadyz reports readiness: the catalog snapshot is loaded and Redis
// and PG are reachable. It returns 503 service_unavailable otherwise.
func (s *service) handleReadyz(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if s.drainer.Draining() || !s.catalog.Loaded() {
		apperror.Write(w, r, apperror.NewV1("service_unavailable", ""))
		return
	}
	if s.db != nil {
		if err := s.db.PingContext(ctx); err != nil {
			apperror.Write(w, r, apperror.NewV1("service_unavailable", ""))
			return
		}
	}
	if s.rds != nil && !s.rds.PingCtx(ctx) {
		apperror.Write(w, r, apperror.NewV1("service_unavailable", ""))
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"status":"ok"}` + "\n"))
}
