package server_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/metering"
	"github.com/poorCode/sass-platform/backend/internal/metrics"
	"github.com/poorCode/sass-platform/backend/internal/obslog"
	"github.com/poorCode/sass-platform/backend/internal/otelx"
	"github.com/poorCode/sass-platform/backend/internal/partition"
	"github.com/poorCode/sass-platform/backend/usage/internal/config"
	"github.com/poorCode/sass-platform/backend/usage/internal/consumer"
	"github.com/poorCode/sass-platform/backend/usage/internal/server"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/zeromicro/go-zero/core/logx"
	"github.com/zeromicro/go-zero/core/proc"
	"github.com/zeromicro/go-zero/core/service"
	"github.com/zeromicro/go-zero/core/stores/redis"
	"github.com/zeromicro/go-zero/rest"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func (s *syncBuffer) lines(t *testing.T) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(s.String()), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("non-JSON log line %q: %v", line, err)
		}
		out = append(out, m)
	}
	return out
}

func captureLogx(t *testing.T) *syncBuffer {
	t.Helper()
	b := &syncBuffer{}
	old := logx.Reset()
	logx.SetWriter(obslog.NewScrubWriter(logx.NewWriter(b)))
	logx.SetLevel(logx.InfoLevel)
	t.Cleanup(func() { logx.SetWriter(old); logx.SetLevel(logx.InfoLevel) })
	return b
}

func startUsage(t *testing.T, db *sql.DB, rds *redis.Redis, stream string) string {
	t.Helper()
	port := freePort(t)
	lc := logx.LogConf{Mode: "console", Level: "error"}
	obslog.ApplyLogConf(&lc, "usage")
	c := config.Config{
		RestConf: rest.RestConf{
			ServiceConf: service.ServiceConf{Name: "usage-test", Log: lc},
			Host:        "127.0.0.1", Port: port,
		},
		Consumer: config.ConsumerConf{Stream: stream, DeadLetter: stream + ":dead", Group: "usage_" + stream, Block: 10 * time.Millisecond},
		Jobs:     config.JobsConf{Interval: time.Hour, LookbackDays: 1, ReconcileProjectIDs: []string{"prj_none_" + stream}},
	}
	p := server.New(c, db, rds)
	done := make(chan struct{})
	go func() { defer close(done); p.Server.Start() }()
	t.Cleanup(func() {
		proc.Shutdown()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
	})
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond); err == nil {
			conn.Close()
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	return "http://" + addr
}

// T-OBS-02: every usage request emits a unified summary log; /readyz also
// refreshes the infrastructure availability metrics. /metrics is not exposed
// on the business port (internal DevServer only).
func TestOBS_UsageSummaryLogAndNoMetricsOnBusinessPort(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	rds := redis.MustNewRedis(redis.RedisConf{Host: dbtest.RedisAddr(), Type: "node", NonBlock: true, PingTimeout: 100 * time.Millisecond})
	base := startUsage(t, db, rds, strings.ToLower(ids.Real("u_obs_")))
	buf := captureLogx(t)
	if code, body := get(t, base+"/readyz"); code != http.StatusOK || body != "{\"status\":\"ok\"}\n" {
		t.Fatalf("readyz = %d %q", code, body)
	}
	// /metrics is not on the main port (DevServer internal port only).
	if code, _ := get(t, base+"/metrics"); code != http.StatusNotFound && code != http.StatusMethodNotAllowed {
		t.Fatalf("/metrics on business port = %d, want 404/405", code)
	}
	var summary map[string]any
	for _, l := range buf.lines(t) {
		if l["msg"] == obslog.SummaryMessage {
			summary = l
		}
	}
	if summary == nil {
		t.Fatalf("no summary log: %s", buf.String())
	}
	if summary["service"] != "usage" || summary["endpoint"] != "/readyz" || summary["http_status"] != float64(200) {
		t.Errorf("summary = %v", summary)
	}
	if !strings.HasPrefix(summary["request_id"].(string), "req_") {
		t.Errorf("request_id = %v", summary["request_id"])
	}
	if _, ok := summary["latency_ms"]; !ok {
		t.Error("latency_ms missing")
	}
}

// T-OBS-03: consuming a metering event produces a consume → db.insert →
// aggregate span chain (linked parent/child) and records metering metrics.
func TestOBS_ConsumerSpansBreakdown(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	shutdown, err := otelx.SetupWithExporter(otelx.Config{ServiceName: "usage", SamplingRatio: 1.0}, exp)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = shutdown(context.Background()) })
	exp.Reset()

	db, _ := dbtest.TempDB(t)
	rds := redis.MustNewRedis(redis.RedisConf{Host: dbtest.RedisAddr(), Type: "node", NonBlock: true})
	suffix := strings.ToLower(ids.Real("u_span_"))
	stream := "metering:test:" + suffix
	at := time.Now().UTC()
	for _, tb := range []string{"usage_events", "call_records", "usage_aggregates"} {
		if _, err := partition.EnsureMonth(context.Background(), db, tb, at); err != nil {
			t.Fatal(err)
		}
	}
	// Enqueue one metering event.
	reqID := "req_01SPANTEST" + strings.ToUpper(suffix)
	ev := metering.Event{
		CallRecord: metering.CallRecord{
			RequestID: reqID, OrgID: "org_1", ProjectID: "prj_1", APIKeyID: "key_1",
			Endpoint: "/v1/chat/completions", HTTPStatus: 200, Metered: true, RecordedAt: at,
		},
		UsageEvent: &metering.UsageEvent{
			RequestID: reqID, OrgID: "org_1", ProjectID: "prj_1", APIKeyID: "key_1",
			ModelID: "mdl_1", ModelName: "gpt-x", InputTokens: 3, OutputTokens: 2, TotalTokens: 5,
			Status: metering.StatusSuccess, EventTime: at,
		},
	}
	if err := metering.NewRedisEnqueuer(rds, stream, 0).Enqueue(context.Background(), ev); err != nil {
		t.Fatal(err)
	}
	c := consumer.New(db, rds, consumer.Config{
		Stream: stream, DeadLetter: stream + ":dead", Group: "usage_" + suffix, ConsumerName: "c1",
		Block: 10 * time.Millisecond, ClaimInterval: time.Hour,
	})
	defer c.Close()
	if _, err := c.ProcessOnce(context.Background()); err != nil {
		t.Fatalf("ProcessOnce: %v", err)
	}

	var byName = map[string]tracetest.SpanStub{}
	for _, s := range exp.GetSpans() {
		byName[s.Name] = s
	}
	for _, want := range []string{"consume", "db.insert", "aggregate"} {
		if _, ok := byName[want]; !ok {
			t.Fatalf("missing span %q; got %v", want, spanNames(exp.GetSpans()))
		}
	}
	if byName["db.insert"].Parent.SpanID() != byName["consume"].SpanContext.SpanID() {
		t.Errorf("db.insert parent = %v, want consume", byName["db.insert"].Parent.SpanID())
	}
	// Spec chain: consume → db.insert → aggregate.
	if byName["aggregate"].Parent.SpanID() != byName["db.insert"].SpanContext.SpanID() {
		t.Errorf("aggregate parent = %v, want db.insert", byName["aggregate"].Parent.SpanID())
	}
	if byName["consume"].Parent.IsValid() {
		t.Errorf("consume should be a root span for the batch, got parent %v", byName["consume"].Parent)
	}
	if byName["consume"].SpanKind != trace.SpanKindConsumer {
		t.Errorf("consume span kind = %v, want consumer", byName["consume"].SpanKind)
	}
	// Span attributes never carry the call record body/tokens values (safe
	// attributes only: request_id, event count).
	for _, s := range exp.GetSpans() {
		for _, a := range s.Attributes {
			if strings.Contains(string(a.Key), "body") || strings.Contains(string(a.Key), "token") {
				t.Errorf("span %q has unsafe attr %q", s.Name, a.Key)
			}
		}
	}
}

func spanNames(stubs []tracetest.SpanStub) []string {
	out := make([]string, len(stubs))
	for i, s := range stubs {
		out[i] = s.Name
	}
	return out
}

// Review A22: usage's /healthz + /readyz probes are not control-plane
// requests: they must not increment console_api_requests_total.
func TestOBS_UsageProbesDoNotIncrementConsoleRequests(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	rds := redis.MustNewRedis(redis.RedisConf{Host: dbtest.RedisAddr(), Type: "node", NonBlock: true, PingTimeout: 100 * time.Millisecond})
	base := startUsage(t, db, rds, strings.ToLower(ids.Real("u_obs_m_")))
	before := testutil.ToFloat64(metrics.Default().ConsoleRequests.WithLabelValues("/readyz", "2xx")) +
		testutil.ToFloat64(metrics.Default().ConsoleRequests.WithLabelValues("/healthz", "2xx"))
	if code, _ := get(t, base+"/readyz"); code != http.StatusOK {
		t.Fatalf("readyz = %d", code)
	}
	if code, _ := get(t, base+"/healthz"); code != http.StatusOK {
		t.Fatalf("healthz = %d", code)
	}
	after := testutil.ToFloat64(metrics.Default().ConsoleRequests.WithLabelValues("/readyz", "2xx")) +
		testutil.ToFloat64(metrics.Default().ConsoleRequests.WithLabelValues("/healthz", "2xx"))
	if after != before {
		t.Fatalf("console_api_requests_total changed by usage probes: %v -> %v", before, after)
	}
}
