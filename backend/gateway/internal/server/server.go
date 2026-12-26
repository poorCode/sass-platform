// Package server builds the gateway HTTP server: the explicit /v1 routes
// (POST /v1/chat/completions, POST /v1/embeddings, GET /v1/models,
// GET /v1/models/:id), the health probes and the global middleware chain
// (docs/architecture/data-plane-gateway.md §1-§2). main and the HTTP
// integration tests share it.
package server

import (
	"database/sql"
	"errors"
	"net/http"

	"github.com/poorCode/sass-platform/backend/gateway/internal/config"
	"github.com/poorCode/sass-platform/backend/gateway/internal/httpmw"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/obslog"
	"github.com/poorCode/sass-platform/backend/internal/otelx"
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

// NotFoundHandler writes the platform 404 not_found envelope. go-zero
// dispatches this handler outside the global middleware chain, so RequestID,
// the tracing server span and the unified summary log are applied explicitly.
func NotFoundHandler() http.Handler {
	return handlerOutsideChain(func(w http.ResponseWriter, r *http.Request) {
		writeV1Error(w, r, apperror.NotFound())
	})
}

// NotAllowedHandler writes the platform 405 method_not_allowed envelope.
func NotAllowedHandler() http.Handler {
	return handlerOutsideChain(func(w http.ResponseWriter, r *http.Request) {
		writeV1Error(w, r, apperror.NewV1("method_not_allowed", ""))
	})
}

// handlerOutsideChain wraps a 404/405 handler with RequestID + tracing +
// obslog (no business metrics: 404/405 are not gateway request outcomes).
func handlerOutsideChain(h http.HandlerFunc) http.Handler {
	return otelx.WrapHandler(obslog.ServiceGateway, httpmw.WithRequestID(obslog.Wrap(obslog.ServiceGateway, h)))
}

// writeV1Error writes a /v1 platform error envelope and enforces the
// v1-contract §6 retry header: every 4xx except 408/409/429 carries
// x-should-retry: false unless the error already set it (e.g. the 429
// limiter headers).
func writeV1Error(w http.ResponseWriter, r *http.Request, err error) {
	var appErr *apperror.Error
	if errors.As(err, &appErr) && appErr != nil {
		if appErr.Status >= 400 && appErr.Status < 500 &&
			appErr.Status != http.StatusRequestTimeout &&
			appErr.Status != http.StatusConflict &&
			appErr.Status != http.StatusTooManyRequests {
			if appErr.Headers == nil {
				appErr.Headers = map[string]string{}
			}
			if _, ok := appErr.Headers["x-should-retry"]; !ok {
				appErr.Headers["x-should-retry"] = "false"
			}
		}
	}
	apperror.Write(w, r, err)
}

// New builds the rest.Server with all routes registered but not yet started.
func New(c config.Config, db *sql.DB, rds *redis.Redis) *rest.Server {
	return NewWithClock(c, db, rds, clock.System{})
}

// NewWithClock builds the rest.Server with an injectable clock for tests.
func NewWithClock(c config.Config, db *sql.DB, rds *redis.Redis, clk clock.Clock) *rest.Server {
	Init()
	obslog.ApplyLogConf(&c.Log, obslog.ServiceGateway)
	obslog.DisableNativeRequestLogging(&c.RestConf)
	svc := newService(c, db, rds, clk)
	srv := rest.MustNewServer(c.RestConf,
		rest.WithNotFoundHandler(NotFoundHandler()),
		rest.WithNotAllowedHandler(NotAllowedHandler()),
	)
	obslog.AddServiceFields(obslog.ServiceGateway)
	otelx.InstallFromEnv(obslog.ServiceGateway)

	// Middleware order, outermost first: RequestID (generated before auth and
	// written on every response including 401/429/5xx and streamed responses,
	// v1-contract §4) → OTel server span (extracts incoming traceparent) →
	// request_id span attribute → unified summary log + business metrics.
	srv.Use(httpmw.RequestID)
	srv.Use(otelx.Middleware(obslog.ServiceGateway))
	srv.Use(otelx.RequestIDAttr())
	srv.Use(svc.logMiddleware())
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

// logMiddleware emits the one-per-request summary log (T-OBS-02) and feeds the
// gateway business metrics (observability.md §3.1).
func (s *service) logMiddleware() func(http.HandlerFunc) http.HandlerFunc {
	return obslog.Middleware(obslog.ServiceGateway,
		obslog.WithOnStart(func(endpoint string) {
			s.metrics.GatewayRequestStart()
		}),
		obslog.WithOnFinish(func(sum obslog.Summary) {
			var ttft *int
			if sum.HasTTFT {
				v := sum.TTFTMs
				ttft = &v
			}
			s.metrics.GatewayRequestDone(sum.Endpoint, sum.Model, sum.HTTPStatus, sum.LatencyMs, ttft)
			if sum.HasStream {
				s.metrics.RecordStream(sum.Endpoint)
				if sum.StreamInterrupted {
					s.metrics.RecordStreamInterrupted(sum.Endpoint)
				}
			}
		}),
	)
}

// handleHealthz is the liveness probe: the process is up
// (data-plane-gateway §8).
func (s *service) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"status":"ok"}` + "\n"))
}

// handleReadyz reports readiness: the catalog snapshot is loaded and Redis
// and PG are reachable. It returns 503 service_unavailable otherwise. It also
// refreshes the infrastructure availability / connection-pool metrics
// (observability.md §3.5).
func (s *service) handleReadyz(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	s.metrics.RecordInfraHealth(ctx, s.db, s.rds)
	if s.drainer.Draining() || !s.catalog.Loaded() {
		writeV1Error(w, r, apperror.NewV1("service_unavailable", ""))
		return
	}
	if s.db != nil {
		if err := s.db.PingContext(ctx); err != nil {
			writeV1Error(w, r, apperror.NewV1("service_unavailable", ""))
			return
		}
	}
	if s.rds != nil && !s.rds.PingCtx(ctx) {
		writeV1Error(w, r, apperror.NewV1("service_unavailable", ""))
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"status":"ok"}` + "\n"))
}
