// Package metrics defines the platform's Prometheus business metrics
// (docs/operations/observability.md §3): data plane (gateway), upstream Router
// per instance, metering (usage), control plane (console-api) and
// infrastructure (PG/Redis availability, connection pool).
//
// The metrics are registered on the Prometheus default registry so go-zero's
// DevServer /metrics endpoint (promhttp.Handler() over the default gatherer)
// exposes them on the internal port only. Tests build an isolated Registry
// with NewRegistry(prometheus.NewRegistry()) instead of touching the default.
package metrics

import (
	"context"
	"database/sql"
	"sync"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// StatusClass maps an HTTP status to a coarse class label (2xx/3xx/4xx/5xx).
func StatusClass(status int) string {
	switch {
	case status >= 500:
		return "5xx"
	case status >= 400:
		return "4xx"
	case status >= 300:
		return "3xx"
	case status >= 200:
		return "2xx"
	default:
		return "1xx"
	}
}

// GatewayErrorClass maps a gateway request outcome (status + error code) to
// the error classification of observability.md §3.1:
// platform-rejected 4xx / 429 rate-limited / 5xx upstream.
func GatewayErrorClass(status int, errorCode string) string {
	switch {
	case status == 429:
		return "rate_limited"
	case status >= 500:
		return "server_5xx"
	case status >= 400:
		return "client_4xx"
	default:
		return "ok"
	}
}

func normEndpoint(endpoint string) string {
	if endpoint == "" {
		return "/"
	}
	return endpoint
}

func normModel(model string) string {
	if model == "" {
		return "unknown"
	}
	return model
}

// Registry holds every business metric instrument.
type Registry struct {
	// Data plane (gateway).
	GatewayRequests          *prometheus.CounterVec   // endpoint, model, class
	GatewayRequestDuration   *prometheus.HistogramVec // endpoint
	GatewayTTFT              *prometheus.HistogramVec // model
	GatewayStreams           *prometheus.CounterVec   // endpoint
	GatewayStreamInterrupts  *prometheus.CounterVec   // endpoint
	GatewayInflight          prometheus.Gauge
	GatewayBreakerOpen       prometheus.Gauge
	GatewayAuthFallbacks     prometheus.Counter
	GatewayRateLimitFailOpen prometheus.Counter

	// Upstream Router per instance.
	RouterRequests        *prometheus.CounterVec   // instance, result
	RouterRequestDuration *prometheus.HistogramVec // instance
	RouterBreakerState    *prometheus.GaugeVec     // instance

	// Metering (usage).
	MeteringStreamLength  prometheus.Gauge
	MeteringConsumerLag   prometheus.Gauge
	MeteringXADDFailures  prometheus.Counter
	MeteringSpoolFiles    prometheus.Gauge
	MeteringDeadLetters   prometheus.Gauge
	MeteringReconcileDiff prometheus.Gauge

	// Control plane (console-api / ops-api).
	ConsoleRequests         *prometheus.CounterVec // endpoint, class
	OpsRequests             *prometheus.CounterVec // endpoint, class
	ConsoleLoginFailures    prometheus.Counter
	ConsoleLoginSuccesses   prometheus.Counter
	ConsoleSessionFallbacks prometheus.Counter
	ConsoleClientErrors     prometheus.Counter

	// Infrastructure.
	InfraDependencyUp      *prometheus.GaugeVec // dependency
	InfraPGPoolConnections *prometheus.GaugeVec // state

	breakerMu   sync.Mutex
	breakerOpen map[string]bool
}

// NewRegistry creates the business metrics and registers them on reg.
func NewRegistry(reg prometheus.Registerer) *Registry {
	m := &Registry{
		breakerOpen: map[string]bool{},
		GatewayRequests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_requests_total",
			Help: "Gateway requests by endpoint, model and error classification (ok/client_4xx/rate_limited/server_5xx).",
		}, []string{"endpoint", "model", "class"}),
		GatewayRequestDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "gateway_request_duration_ms",
			Help:    "Gateway request latency in milliseconds.",
			Buckets: []float64{5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000, 10000, 30000, 60000},
		}, []string{"endpoint"}),
		GatewayTTFT: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "gateway_ttft_ms",
			Help:    "Gateway streaming time to first token in milliseconds.",
			Buckets: []float64{50, 100, 250, 500, 1000, 2500, 5000, 10000, 20000, 30000, 60000},
		}, []string{"model"}),
		GatewayStreams: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_streams_total",
			Help: "Gateway streaming responses started.",
		}, []string{"endpoint"}),
		GatewayStreamInterrupts: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_stream_interruptions_total",
			Help: "Gateway streaming responses interrupted (client disconnect or upstream failure mid-stream).",
		}, []string{"endpoint"}),
		GatewayInflight: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "gateway_inflight_requests",
			Help: "Gateway requests currently being processed.",
		}),
		GatewayBreakerOpen: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "gateway_breaker_open_instances",
			Help: "Number of gateway Router circuit breakers currently open.",
		}),
		GatewayAuthFallbacks: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "gateway_auth_redis_fallbacks_total",
			Help: "API-key auth requests that fell back to PostgreSQL (Redis cache miss or error).",
		}),
		GatewayRateLimitFailOpen: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "gateway_ratelimit_fail_open_total",
			Help: "Rate-limit decisions allowed without consulting Redis because the limiter Redis failed (fail-open, ADR-0007).",
		}),
		RouterRequests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "router_requests_total",
			Help: "Upstream Router requests per instance by result (success/upstream_error/upstream_timeout/...).",
		}, []string{"instance", "result"}),
		RouterRequestDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "router_request_duration_ms",
			Help:    "Upstream Router request latency in milliseconds per instance.",
			Buckets: []float64{5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000, 10000, 30000, 60000},
		}, []string{"instance"}),
		RouterBreakerState: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "router_breaker_state",
			Help: "Upstream Router circuit breaker state per instance (1=open, 0=closed).",
		}, []string{"instance"}),
		MeteringStreamLength: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "metering_stream_length",
			Help: "Length of the metering:events Redis stream.",
		}),
		MeteringConsumerLag: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "metering_consumer_lag",
			Help: "Pending (unacknowledged) entries in the metering consumer group.",
		}),
		MeteringXADDFailures: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "metering_xadd_failures_total",
			Help: "Metering XADD failures (silent metering loss signal).",
		}),
		MeteringSpoolFiles: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "metering_spool_files",
			Help: "Number of disk spool files awaiting replay (XADD and direct PG write both failed).",
		}),
		MeteringDeadLetters: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "metering_dead_letter_length",
			Help: "Length of the metering dead-letter stream.",
		}),
		MeteringReconcileDiff: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "metering_daily_reconciliation_diff",
			Help: "Daily monthly-quota reconciliation difference ratio.",
		}),
		ConsoleRequests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "console_api_requests_total",
			Help: "Control-plane requests by endpoint and status class.",
		}, []string{"endpoint", "class"}),
		OpsRequests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "ops_api_requests_total",
			Help: "Ops backoffice API requests by endpoint and status class.",
		}, []string{"endpoint", "class"}),
		ConsoleLoginFailures: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "console_login_failures_total",
			Help: "Console login failures.",
		}),
		ConsoleLoginSuccesses: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "console_login_successes_total",
			Help: "Console login successes.",
		}),
		ConsoleSessionFallbacks: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "console_session_redis_fallbacks_total",
			Help: "Console session validations that fell back to PostgreSQL (Redis miss or error).",
		}),
		ConsoleClientErrors: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "console_client_errors_total",
			Help: "Client error reports accepted by POST /console/api/client-errors.",
		}),
		InfraDependencyUp: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "infra_dependency_up",
			Help: "Dependency availability probe (1=up, 0=down).",
		}, []string{"dependency"}),
		InfraPGPoolConnections: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "infra_pg_pool_connections",
			Help: "PostgreSQL connection pool state.",
		}, []string{"state"}),
	}
	reg.MustRegister(
		m.GatewayRequests, m.GatewayRequestDuration, m.GatewayTTFT,
		m.GatewayStreams, m.GatewayStreamInterrupts,
		m.GatewayInflight, m.GatewayBreakerOpen, m.GatewayAuthFallbacks, m.GatewayRateLimitFailOpen,
		m.RouterRequests, m.RouterRequestDuration, m.RouterBreakerState,
		m.MeteringStreamLength, m.MeteringConsumerLag, m.MeteringXADDFailures,
		m.MeteringSpoolFiles, m.MeteringDeadLetters, m.MeteringReconcileDiff,
		m.ConsoleRequests, m.OpsRequests, m.ConsoleLoginFailures, m.ConsoleLoginSuccesses,
		m.ConsoleSessionFallbacks, m.ConsoleClientErrors,
		m.InfraDependencyUp, m.InfraPGPoolConnections,
	)
	return m
}

var (
	defaultOnce sync.Once
	defaultReg  *Registry
)

// Default returns the process-wide registry registered on the Prometheus
// default registry (served by go-zero DevServer /metrics).
func Default() *Registry {
	defaultOnce.Do(func() {
		defaultReg = NewRegistry(prometheus.DefaultRegisterer)
	})
	return defaultReg
}

// ---------------------------------------------------------------------------
// Data plane
// ---------------------------------------------------------------------------

// GatewayRequestStart increments the in-flight concurrency gauge.
func (m *Registry) GatewayRequestStart() {
	if m == nil {
		return
	}
	m.GatewayInflight.Inc()
}

// GatewayRequestDone records a finished gateway request: request count with
// error class, latency histogram and (for streams) TTFT histogram. ttftMs is
// nil for non-streaming requests.
func (m *Registry) GatewayRequestDone(endpoint, model string, status, latencyMs int, ttftMs *int) {
	if m == nil {
		return
	}
	endpoint = normEndpoint(endpoint)
	model = normModel(model)
	m.GatewayInflight.Dec()
	m.GatewayRequests.WithLabelValues(endpoint, model, GatewayErrorClass(status, "")).Inc()
	m.GatewayRequestDuration.WithLabelValues(endpoint).Observe(float64(latencyMs))
	if ttftMs != nil {
		m.GatewayTTFT.WithLabelValues(model).Observe(float64(*ttftMs))
	}
}

// RecordStream counts a started streaming response.
func (m *Registry) RecordStream(endpoint string) {
	if m == nil {
		return
	}
	m.GatewayStreams.WithLabelValues(normEndpoint(endpoint)).Inc()
}

// RecordStreamInterrupted counts an interrupted streaming response.
func (m *Registry) RecordStreamInterrupted(endpoint string) {
	if m == nil {
		return
	}
	m.GatewayStreamInterrupts.WithLabelValues(normEndpoint(endpoint)).Inc()
}

// SetBreakerOpenInstances sets the number of open Router circuit breakers.
func (m *Registry) SetBreakerOpenInstances(n int) {
	if m == nil {
		return
	}
	m.GatewayBreakerOpen.Set(float64(n))
}

// AuthRedisFallback counts an API-key auth request that fell back to PG.
func (m *Registry) AuthRedisFallback() {
	if m == nil {
		return
	}
	m.GatewayAuthFallbacks.Inc()
}

// RateLimitFailOpen counts a limiter decision that failed open because the
// limiter Redis was unavailable (ADR-0007; observability.md §3.1/§4).
func (m *Registry) RateLimitFailOpen() {
	if m == nil {
		return
	}
	m.GatewayRateLimitFailOpen.Inc()
}

// RouterForward records one upstream Router forward attempt.
func (m *Registry) RouterForward(instance, result string, latencyMs int) {
	if m == nil {
		return
	}
	if instance == "" {
		instance = "unknown"
	}
	m.RouterRequests.WithLabelValues(instance, result).Inc()
	m.RouterRequestDuration.WithLabelValues(instance).Observe(float64(latencyMs))
}

// SetRouterBreakerState records one Router instance's breaker state (true =
// open) and keeps the aggregate open-instances gauge in sync.
func (m *Registry) SetRouterBreakerState(instance string, open bool) {
	if m == nil {
		return
	}
	if instance == "" {
		instance = "unknown"
	}
	v := 0.0
	if open {
		v = 1.0
	}
	m.RouterBreakerState.WithLabelValues(instance).Set(v)
	m.breakerMu.Lock()
	if open {
		m.breakerOpen[instance] = true
	} else {
		delete(m.breakerOpen, instance)
	}
	n := len(m.breakerOpen)
	m.breakerMu.Unlock()
	m.GatewayBreakerOpen.Set(float64(n))
}

// ---------------------------------------------------------------------------
// Metering
// ---------------------------------------------------------------------------

func (m *Registry) SetMeteringStreamLength(n int64) {
	if m != nil {
		m.MeteringStreamLength.Set(float64(n))
	}
}

func (m *Registry) SetConsumerLag(n int64) {
	if m != nil {
		m.MeteringConsumerLag.Set(float64(n))
	}
}

func (m *Registry) AddXADDFailure() {
	if m != nil {
		m.MeteringXADDFailures.Inc()
	}
}

func (m *Registry) SetSpoolFiles(n int) {
	if m != nil {
		m.MeteringSpoolFiles.Set(float64(n))
	}
}

func (m *Registry) SetDeadLetterLength(n int64) {
	if m != nil {
		m.MeteringDeadLetters.Set(float64(n))
	}
}

func (m *Registry) SetDailyReconciliationDiff(ratio float64) {
	if m != nil {
		m.MeteringReconcileDiff.Set(ratio)
	}
}

// ---------------------------------------------------------------------------
// Control plane
// ---------------------------------------------------------------------------

// ConsoleRequest counts a control-plane request by endpoint and status class.
func (m *Registry) ConsoleRequest(endpoint string, status int) {
	if m == nil {
		return
	}
	m.ConsoleRequests.WithLabelValues(normEndpoint(endpoint), StatusClass(status)).Inc()
}

// OpsRequest counts an ops-backoffice request by endpoint and status class
// (separate from console_api_requests_total so the console 5xx-rate alert
// never sees ops-api traffic; observability.md §3.4).
func (m *Registry) OpsRequest(endpoint string, status int) {
	if m == nil {
		return
	}
	m.OpsRequests.WithLabelValues(normEndpoint(endpoint), StatusClass(status)).Inc()
}

func (m *Registry) LoginFailure() {
	if m != nil {
		m.ConsoleLoginFailures.Inc()
	}
}

func (m *Registry) LoginSuccess() {
	if m != nil {
		m.ConsoleLoginSuccesses.Inc()
	}
}

func (m *Registry) SessionRedisFallback() {
	if m != nil {
		m.ConsoleSessionFallbacks.Inc()
	}
}

func (m *Registry) ClientError() {
	if m != nil {
		m.ConsoleClientErrors.Inc()
	}
}

// ---------------------------------------------------------------------------
// Infrastructure
// ---------------------------------------------------------------------------

func (m *Registry) SetDependencyUp(dep string, up bool) {
	if m == nil {
		return
	}
	v := 0.0
	if up {
		v = 1.0
	}
	m.InfraDependencyUp.WithLabelValues(dep).Set(v)
}

// SetPGPoolStats records the PostgreSQL connection pool state.
func (m *Registry) SetPGPoolStats(st sql.DBStats) {
	if m == nil {
		return
	}
	m.InfraPGPoolConnections.WithLabelValues("open").Set(float64(st.OpenConnections))
	m.InfraPGPoolConnections.WithLabelValues("in_use").Set(float64(st.InUse))
	m.InfraPGPoolConnections.WithLabelValues("idle").Set(float64(st.Idle))
	m.InfraPGPoolConnections.WithLabelValues("max").Set(float64(st.MaxOpenConnections))
}

// RecordInfraHealth probes PG and Redis availability and records the pool
// stats. Nil handles are reported as down (0); errors are swallowed because
// this runs from the readiness/periodic path.
func (m *Registry) RecordInfraHealth(ctx context.Context, db *sql.DB, rds *redis.Redis) {
	if m == nil {
		return
	}
	pgUp := false
	if db != nil {
		if err := db.PingContext(ctx); err == nil {
			pgUp = true
		}
		m.SetPGPoolStats(db.Stats())
	}
	m.SetDependencyUp("postgres", pgUp)
	redisUp := rds != nil && rds.PingCtx(ctx)
	m.SetDependencyUp("redis", redisUp)
}
