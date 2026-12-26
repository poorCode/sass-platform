package metrics_test

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/metrics"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

func gatherNames(t *testing.T, reg prometheus.Gatherer) map[string]bool {
	t.Helper()
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}
	out := map[string]bool{}
	for _, mf := range mfs {
		out[mf.GetName()] = true
	}
	return out
}

func TestNewRegistry_ExposesAllSpecifiedBusinessMetrics(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := metrics.NewRegistry(reg)
	if m == nil {
		t.Fatal("NewRegistry returned nil")
	}
	// Touch every metric once so vectors appear in Gather.
	m.GatewayRequestStart()
	ttft := 40
	m.GatewayRequestDone("/v1/chat/completions", "gpt-x", 200, 12, &ttft)
	m.RecordStream("/v1/chat/completions")
	m.RecordStreamInterrupted("/v1/chat/completions")
	m.SetBreakerOpenInstances(1)
	m.AuthRedisFallback()
	m.RateLimitFailOpen()
	m.RouterForward("http://router-1:9000", "success", 10)
	m.SetRouterBreakerState("http://router-1:9000", true)
	m.SetMeteringStreamLength(5)
	m.SetConsumerLag(2)
	m.AddXADDFailure()
	m.SetSpoolFiles(1)
	m.SetDeadLetterLength(0)
	m.SetDailyReconciliationDiff(0.25)
	m.ConsoleRequest("/console/api/keys", 500)
	m.OpsRequest("/ops/api/models", 200)
	m.LoginFailure()
	m.LoginSuccess()
	m.SessionRedisFallback()
	m.ClientError()
	m.SetDependencyUp("postgres", true)
	m.SetDependencyUp("redis", false)
	m.SetPGPoolStats(sql.DBStats{OpenConnections: 3, InUse: 1, Idle: 2, MaxOpenConnections: 10})

	names := gatherNames(t, reg)
	want := []string{
		// data plane
		"gateway_requests_total", "gateway_request_duration_ms", "gateway_ttft_ms",
		"gateway_streams_total", "gateway_stream_interruptions_total",
		"gateway_inflight_requests", "gateway_breaker_open_instances",
		"gateway_auth_redis_fallbacks_total", "gateway_ratelimit_fail_open_total",
		// router
		"router_requests_total", "router_request_duration_ms", "router_breaker_state",
		// metering
		"metering_stream_length", "metering_consumer_lag", "metering_xadd_failures_total",
		"metering_spool_files", "metering_dead_letter_length", "metering_daily_reconciliation_diff",
		// control plane
		"console_api_requests_total", "ops_api_requests_total", "console_login_failures_total", "console_login_successes_total",
		"console_session_redis_fallbacks_total", "console_client_errors_total",
		// infra
		"infra_dependency_up", "infra_pg_pool_connections",
	}
	for _, n := range want {
		if !names[n] {
			t.Errorf("metric %q not registered; got %v", n, sortedKeys(names))
		}
	}
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func TestGatewayRequestDone_RecordsLabelsAndClassification(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := metrics.NewRegistry(reg)

	m.GatewayRequestStart()
	m.GatewayRequestStart()
	if got := testutil.ToFloat64(m.GatewayInflight); got != 2 {
		t.Fatalf("inflight = %v, want 2", got)
	}
	cases := []struct {
		status int
		class  string
		model  string
	}{
		{200, "ok", "gpt-x"},
		{400, "client_4xx", "gpt-x"},
		{429, "rate_limited", "gpt-x"},
		{502, "server_5xx", "gpt-x"},
		{500, "server_5xx", ""},
	}
	for _, tc := range cases {
		m.GatewayRequestDone("/v1/chat/completions", tc.model, tc.status, 10, nil)
	}
	// Counters with verified label sets.
	for _, tc := range cases {
		model := tc.model
		if model == "" {
			model = "unknown"
		}
		got := testutil.ToFloat64(m.GatewayRequests.WithLabelValues("/v1/chat/completions", model, tc.class))
		if got != 1 {
			t.Errorf("requests{model=%s,class=%s} = %v, want 1", model, tc.class, got)
		}
	}
	if got := testutil.ToFloat64(m.GatewayRequests.WithLabelValues("/v1/chat/completions", "gpt-x", "server_5xx")); got != 1 {
		t.Errorf("server_5xx = %v", got)
	}

	// TTFT histogram only observed when provided.
	ttft := 120
	m.GatewayRequestDone("/v1/chat/completions", "gpt-x", 200, 500, &ttft)
	if got := histogramCount(t, reg, "gateway_ttft_ms"); got != 1 {
		t.Errorf("ttft count = %v, want 1", got)
	}
	if got := histogramCount(t, reg, "gateway_request_duration_ms"); got < 6 {
		t.Errorf("duration count = %v, want >= 6", got)
	}
}

func histogramCount(t *testing.T, reg *prometheus.Registry, name string) uint64 {
	t.Helper()
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, mf := range mfs {
		if mf.GetName() == name {
			var total uint64
			for _, m := range mf.GetMetric() {
				total += m.GetHistogram().GetSampleCount()
			}
			return total
		}
	}
	t.Fatalf("histogram %q not found", name)
	return 0
}

func TestStreamAndBreakerMetrics(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := metrics.NewRegistry(reg)
	m.RecordStream("/v1/chat/completions")
	m.RecordStream("/v1/chat/completions")
	m.RecordStreamInterrupted("/v1/chat/completions")
	if got := testutil.ToFloat64(m.GatewayStreams.WithLabelValues("/v1/chat/completions")); got != 2 {
		t.Errorf("streams = %v", got)
	}
	if got := testutil.ToFloat64(m.GatewayStreamInterrupts.WithLabelValues("/v1/chat/completions")); got != 1 {
		t.Errorf("interrupts = %v", got)
	}
	m.SetRouterBreakerState("router-1", true)
	m.SetRouterBreakerState("router-2", false)
	if got := testutil.ToFloat64(m.RouterBreakerState.WithLabelValues("router-1")); got != 1 {
		t.Errorf("router-1 breaker = %v, want 1", got)
	}
	if got := testutil.ToFloat64(m.GatewayBreakerOpen); got != 1 {
		t.Errorf("open breakers = %v, want 1", got)
	}
	m.SetRouterBreakerState("router-1", false)
	if got := testutil.ToFloat64(m.GatewayBreakerOpen); got != 0 {
		t.Errorf("open breakers after close = %v, want 0", got)
	}
	m.SetBreakerOpenInstances(3)
	if got := testutil.ToFloat64(m.GatewayBreakerOpen); got != 3 {
		t.Errorf("SetBreakerOpenInstances = %v", got)
	}
}

func TestRouterForwardMetrics(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := metrics.NewRegistry(reg)
	m.RouterForward("router-1", "success", 15)
	m.RouterForward("router-1", "error", 2000)
	m.RouterForward("router-2", "upstream_error", 100)
	if got := testutil.ToFloat64(m.RouterRequests.WithLabelValues("router-1", "success")); got != 1 {
		t.Errorf("router success = %v", got)
	}
	if got := testutil.ToFloat64(m.RouterRequests.WithLabelValues("router-1", "error")); got != 1 {
		t.Errorf("router error = %v", got)
	}
	if got := histogramCount(t, reg, "router_request_duration_ms"); got != 3 {
		t.Errorf("router duration count = %v, want 3", got)
	}
}

func TestMeteringControlsAndInfraGauges(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := metrics.NewRegistry(reg)
	m.SetMeteringStreamLength(42)
	m.SetConsumerLag(7)
	m.AddXADDFailure()
	m.AddXADDFailure()
	m.SetSpoolFiles(2)
	m.SetDeadLetterLength(1)
	m.SetDailyReconciliationDiff(0.5)
	checks := map[string]float64{
		"metering_stream_length":             42,
		"metering_consumer_lag":              7,
		"metering_xadd_failures_total":       2,
		"metering_spool_files":               2,
		"metering_dead_letter_length":        1,
		"metering_daily_reconciliation_diff": 0.5,
	}
	for name, want := range checks {
		if got := gaugeOrCounterValue(t, reg, name); got != want {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
	m.SetDependencyUp("postgres", true)
	m.SetDependencyUp("redis", false)
	if got := testutil.ToFloat64(m.InfraDependencyUp.WithLabelValues("postgres")); got != 1 {
		t.Errorf("postgres up = %v", got)
	}
	if got := testutil.ToFloat64(m.InfraDependencyUp.WithLabelValues("redis")); got != 0 {
		t.Errorf("redis up = %v", got)
	}
	m.SetPGPoolStats(sql.DBStats{OpenConnections: 5, InUse: 1, Idle: 4, MaxOpenConnections: 10})
	if got := testutil.ToFloat64(m.InfraPGPoolConnections.WithLabelValues("open")); got != 5 {
		t.Errorf("pool open = %v", got)
	}
	if got := testutil.ToFloat64(m.InfraPGPoolConnections.WithLabelValues("in_use")); got != 1 {
		t.Errorf("pool in_use = %v", got)
	}
	if got := testutil.ToFloat64(m.InfraPGPoolConnections.WithLabelValues("max")); got != 10 {
		t.Errorf("pool max = %v", got)
	}
}

func gaugeOrCounterValue(t *testing.T, reg *prometheus.Registry, name string) float64 {
	t.Helper()
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, mf := range mfs {
		if mf.GetName() != name {
			continue
		}
		for _, m := range mf.GetMetric() {
			if m.GetGauge() != nil {
				return m.GetGauge().GetValue()
			}
			if m.GetCounter() != nil {
				return m.GetCounter().GetValue()
			}
		}
	}
	t.Fatalf("metric %q not found", name)
	return 0
}

func TestConsoleMetricsAndClientErrors(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := metrics.NewRegistry(reg)
	m.ConsoleRequest("/console/api/keys", 200)
	m.ConsoleRequest("/console/api/keys", 503)
	m.ConsoleRequest("/console/api/org", 400)
	m.LoginFailure()
	m.LoginFailure()
	m.LoginSuccess()
	m.SessionRedisFallback()
	m.ClientError()

	if got := testutil.ToFloat64(m.ConsoleRequests.WithLabelValues("/console/api/keys", "2xx")); got != 1 {
		t.Errorf("2xx = %v", got)
	}
	if got := testutil.ToFloat64(m.ConsoleRequests.WithLabelValues("/console/api/keys", "5xx")); got != 1 {
		t.Errorf("5xx = %v", got)
	}
	if got := testutil.ToFloat64(m.ConsoleRequests.WithLabelValues("/console/api/org", "4xx")); got != 1 {
		t.Errorf("4xx = %v", got)
	}
	if got := testutil.ToFloat64(m.ConsoleLoginFailures); got != 2 {
		t.Errorf("login failures = %v", got)
	}
	if got := testutil.ToFloat64(m.ConsoleLoginSuccesses); got != 1 {
		t.Errorf("login successes = %v", got)
	}
	if got := testutil.ToFloat64(m.ConsoleSessionFallbacks); got != 1 {
		t.Errorf("session fallbacks = %v", got)
	}
	if got := testutil.ToFloat64(m.ConsoleClientErrors); got != 1 {
		t.Errorf("client errors = %v", got)
	}
}

func TestDefault_IsSingletonOnDefaultRegistry(t *testing.T) {
	a := metrics.Default()
	b := metrics.Default()
	if a != b {
		t.Fatal("Default() is not a singleton")
	}
	if a == nil {
		t.Fatal("Default() returned nil")
	}
	a.ClientError()
	// The default registry exposes the business metrics (go-zero DevServer
	// serves promhttp.Handler() over prometheus.DefaultGatherer).
	if !gatherNames(t, prometheus.DefaultGatherer)["console_client_errors_total"] {
		t.Fatal("default registry missing console_client_errors_total")
	}
}

func TestRecordInfraHealth_NilSafe(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := metrics.NewRegistry(reg)
	// nil db/rds must not panic and mark dependencies down.
	m.RecordInfraHealth(t.Context(), nil, nil)
	if got := testutil.ToFloat64(m.InfraDependencyUp.WithLabelValues("postgres")); got != 0 {
		t.Errorf("postgres with nil db = %v, want 0", got)
	}
	if got := testutil.ToFloat64(m.InfraDependencyUp.WithLabelValues("redis")); got != 0 {
		t.Errorf("redis with nil rds = %v, want 0", got)
	}
}

func TestStatusClass_AndEndpointNormalisation(t *testing.T) {
	if metrics.StatusClass(200) != "2xx" || metrics.StatusClass(404) != "4xx" || metrics.StatusClass(503) != "5xx" {
		t.Fatalf("StatusClass = %q/%q/%q", metrics.StatusClass(200), metrics.StatusClass(404), metrics.StatusClass(503))
	}
	reg := prometheus.NewRegistry()
	m := metrics.NewRegistry(reg)
	m.ConsoleRequest("", 200)
	m.GatewayRequestDone("", "", 200, 1, nil)
	if got := testutil.ToFloat64(m.ConsoleRequests.WithLabelValues("/", "2xx")); got != 1 {
		t.Fatalf("empty endpoint should normalise to /: %v", got)
	}
	if got := testutil.ToFloat64(m.GatewayRequests.WithLabelValues("/", "unknown", "ok")); got != 1 {
		t.Fatalf("empty gateway endpoint/model should normalise: %v", got)
	}
}

func metricString(t *testing.T, reg *prometheus.Registry) string {
	_ = strings.Contains
	t.Helper()
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, mf := range mfs {
		b.WriteString(mf.String())
		b.WriteString("\n")
	}
	return b.String()
}

// The go-zero DevServer /metrics endpoint serves promhttp.Handler() over the
// Prometheus default gatherer: after metrics.Default() is built, the business
// metrics are scrapeable there (internal port only; deployment.md §4).
func TestDefaultMetricsServedByPromHTTPHandler(t *testing.T) {
	m := metrics.Default()
	m.ClientError()
	m.GatewayRequestStart()
	m.GatewayRequestDone("/v1/chat/completions", "gpt-x", 200, 5, nil)
	m.RouterForward("router-1", "success", 5)
	m.SetDependencyUp("postgres", true)
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rec := httptest.NewRecorder()
	promhttp.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("metrics status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, name := range []string{"gateway_requests_total", "router_requests_total", "console_client_errors_total", "infra_dependency_up"} {
		if !strings.Contains(body, name) {
			t.Errorf("/metrics missing %q", name)
		}
	}
}

// Review A22: ops-api requests are counted in their own metric so
// console_api_requests_total stays control-plane only (observability §3.4).
func TestOpsRequest_IsSeparateFromConsoleRequests(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := metrics.NewRegistry(reg)
	m.OpsRequest("/ops/api/models", 200)
	m.OpsRequest("/ops/api/models", 200)
	m.OpsRequest("/ops/api/auth/login", 401)
	if got := testutil.ToFloat64(m.OpsRequests.WithLabelValues("/ops/api/models", "2xx")); got != 2 {
		t.Errorf("ops 2xx = %v, want 2", got)
	}
	if got := testutil.ToFloat64(m.OpsRequests.WithLabelValues("/ops/api/auth/login", "4xx")); got != 1 {
		t.Errorf("ops 4xx = %v, want 1", got)
	}
	names := gatherNames(t, reg)
	if names["console_api_requests_total"] {
		t.Error("console_api_requests_total appeared after ops requests; want it untouched")
	}
	if !names["ops_api_requests_total"] {
		t.Error("ops_api_requests_total missing")
	}
}
