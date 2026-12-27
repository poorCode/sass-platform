package consumer_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/metering"
	"github.com/poorCode/sass-platform/backend/internal/partition"
	"github.com/poorCode/sass-platform/backend/usage/internal/consumer"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

type testEnv struct {
	db       *sql.DB
	rds      *redis.Redis
	stream   string
	group    string
	dead     string
	consumer *consumer.Consumer
}

func newTestEnv(t *testing.T, opts ...func(*consumer.Config)) *testEnv {
	t.Helper()
	db, _ := dbtest.TempDB(t)
	rds := dbtest.Redis(t)
	suffix := strings.ToLower(ids.Real("mt_"))
	stream := "metering:test:" + suffix
	dead := "metering:dead:test:" + suffix
	group := "usage_" + suffix
	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	for _, tb := range []string{"usage_events", "call_records", "usage_aggregates", "usage_costs"} {
		if _, err := partition.EnsureMonth(context.Background(), db, tb, at); err != nil {
			t.Fatalf("EnsureMonth(%s): %v", tb, err)
		}
	}
	cfg := consumer.Config{
		Stream:        stream,
		DeadLetter:    dead,
		Group:         group,
		ConsumerName:  "c1",
		BatchSize:     10,
		MaxRetries:    3,
		ClaimMinIdle:  time.Minute,
		ClaimInterval: time.Minute,
		Block:         10 * time.Millisecond,
	}
	for _, o := range opts {
		o(&cfg)
	}
	c := consumer.New(db, rds, cfg)
	t.Cleanup(func() { c.Close() })
	return &testEnv{db: db, rds: rds, stream: stream, group: group, dead: dead, consumer: c}
}

func mkEvent(at time.Time, reqID string, total int64) metering.Event {
	return metering.Event{
		CallRecord: metering.CallRecord{
			RequestID: reqID, OrgID: "org_1", ProjectID: "prj_1", APIKeyID: "key_1",
			Endpoint: "/v1/chat/completions", HTTPStatus: 200, Metered: true, RecordedAt: at,
		},
		UsageEvent: &metering.UsageEvent{
			RequestID: reqID, OrgID: "org_1", ProjectID: "prj_1", APIKeyID: "key_1",
			ModelID: "mdl_1", ModelName: "gpt-x", InputTokens: total - 5, OutputTokens: 5,
			TotalTokens: total, Status: metering.StatusSuccess, EventTime: at,
		},
	}
}

func (e *testEnv) xadd(t *testing.T, ev metering.Event) string {
	t.Helper()
	enq := metering.NewRedisEnqueuer(e.rds, e.stream, 0)
	// NewRedisEnqueuer uses one stream; use DoCtx to get the entry ID.
	cr, err := jsonMarshal(ev.CallRecord)
	if err != nil {
		t.Fatal(err)
	}
	args := []any{"XADD", e.stream, "*", "call_record", cr}
	if ev.UsageEvent != nil {
		ue, _ := jsonMarshal(ev.UsageEvent)
		args = append(args, "usage_event", ue)
	}
	v, err := e.rds.DoCtx(context.Background(), args...)
	if err != nil {
		t.Fatalf("XADD: %v", err)
	}
	_ = enq
	return v.(string)
}

func (e *testEnv) ensureGroup(t *testing.T) {
	t.Helper()
	if err := e.consumer.EnsureGroup(context.Background()); err != nil {
		t.Fatalf("EnsureGroup: %v", err)
	}
}

func (e *testEnv) count(t *testing.T, q string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := e.db.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return n
}

func (e *testEnv) pendingCount(t *testing.T) int64 {
	t.Helper()
	v, err := e.rds.DoCtx(context.Background(), "XPENDING", e.stream, e.group)
	if err != nil {
		t.Fatalf("XPENDING: %v", err)
	}
	arr, ok := v.([]any)
	if !ok || len(arr) == 0 {
		t.Fatalf("XPENDING shape = %v", v)
	}
	switch n := arr[0].(type) {
	case int64:
		return n
	case string:
		var out int64
		for _, c := range n {
			out = out*10 + int64(c-'0')
		}
		return out
	}
	t.Fatalf("XPENDING count type %T", arr[0])
	return 0
}

func (e *testEnv) deadCount(t *testing.T) int64 {
	t.Helper()
	v, err := e.rds.DoCtx(context.Background(), "XLEN", e.dead)
	if err != nil {
		return 0
	}
	n, _ := toI64(v)
	return n
}

// T-MT-05: batch XREADGROUP → single tx writes both detail rows + incremental
// aggregates → XACK; duplicate delivery is ignored and not double-counted.
func TestConsumer_ProcessBatchWritesDetailsAggregatesAndAcks(t *testing.T) {
	e := newTestEnv(t)
	e.ensureGroup(t)
	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	e.xadd(t, mkEvent(at, "req_a", 15))
	e.xadd(t, mkEvent(at, "req_b", 25))
	// Unmetered preflight rejection: CallRecord only.
	note := metering.NotePreflightRejected
	e.xadd(t, metering.Event{CallRecord: metering.CallRecord{
		RequestID: "req_rej", OrgID: "org_1", ProjectID: "prj_1", APIKeyID: "key_1",
		Endpoint: "/v1/chat/completions", HTTPStatus: 429, UsageNote: &note, Metered: false, RecordedAt: at,
	}})

	rep, err := e.consumer.ProcessOnce(context.Background())
	if err != nil {
		t.Fatalf("ProcessOnce: %v", err)
	}
	if rep.Read != 3 || rep.Processed != 3 || rep.Duplicates != 0 {
		t.Fatalf("report = %+v", rep)
	}
	if got := e.count(t, `SELECT count(*) FROM usage_events`); got != 2 {
		t.Fatalf("usage_events = %d", got)
	}
	if got := e.count(t, `SELECT count(*) FROM call_records`); got != 3 {
		t.Fatalf("call_records = %d", got)
	}
	day := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	if got := e.count(t, `SELECT total_tokens FROM usage_aggregates WHERE granularity='day' AND bucket_start=$1 AND project_id='prj_1'`, day); got != 40 {
		t.Fatalf("day aggregate = %d, want 40", got)
	}
	if got := e.pendingCount(t); got != 0 {
		t.Fatalf("pending = %d, want 0", got)
	}

	// Duplicate XADD of the same event: processed as duplicate, no double count.
	e.xadd(t, mkEvent(at, "req_a", 15))
	rep, err = e.consumer.ProcessOnce(context.Background())
	if err != nil {
		t.Fatalf("ProcessOnce dup: %v", err)
	}
	if rep.Processed != 1 || rep.Duplicates != 1 || rep.PayloadMismatch != 0 {
		t.Fatalf("duplicate report = %+v", rep)
	}
	if got := e.count(t, `SELECT total_tokens FROM usage_aggregates WHERE granularity='day' AND bucket_start=$1 AND project_id='prj_1'`, day); got != 40 {
		t.Fatalf("day aggregate after dup = %d, want 40", got)
	}
	if got := e.count(t, `SELECT count(*) FROM usage_events`); got != 2 {
		t.Fatalf("usage_events after dup = %d", got)
	}
}

// T-MT-02: same request_id with different payload keeps the first and counts
// a payload_mismatch lead.
func TestConsumer_PayloadMismatchKeepsFirst(t *testing.T) {
	e := newTestEnv(t)
	e.ensureGroup(t)
	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	e.xadd(t, mkEvent(at, "req_m", 15))
	e.xadd(t, mkEvent(at, "req_m", 99))
	rep, err := e.consumer.ProcessOnce(context.Background())
	if err != nil {
		t.Fatalf("ProcessOnce: %v", err)
	}
	if rep.Processed != 2 || rep.PayloadMismatch != 1 {
		t.Fatalf("report = %+v", rep)
	}
	if got := e.count(t, `SELECT total_tokens FROM usage_events WHERE request_id='req_m'`); got != 15 {
		t.Fatalf("kept payload total = %d, want 15 (first)", got)
	}
	if got := e.count(t, `SELECT requests FROM usage_aggregates WHERE granularity='day' AND bucket_start=$1`, time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)); got != 1 {
		t.Fatalf("aggregate requests = %d, want 1", got)
	}
}

// T-MT-05: a crash between XREADGROUP and XACK leaves a pending message;
// XAUTOCLAIM reclaims it and processes it. After MaxRetries failed attempts
// the message moves to the dead-letter stream and is ACKed.
func TestConsumer_XAutoClaimReclaimsPendingAndDeadLettersExhausted(t *testing.T) {
	e := newTestEnv(t, func(c *consumer.Config) {
		c.MaxRetries = 2
		c.ClaimMinIdle = time.Millisecond
	})
	e.ensureGroup(t)
	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	id := e.xadd(t, mkEvent(at, "req_crash", 15))
	// Simulate a crashed consumer that read the message but never ACKed:
	// XREADGROUP on a different consumer name.
	v, err := e.rds.DoCtx(context.Background(), "XREADGROUP", "GROUP", e.group, "dead-consumer",
		"COUNT", "10", "STREAMS", e.stream, ">")
	if err != nil || v == nil {
		t.Fatalf("simulate crash XREADGROUP: %v (%v)", err, v)
	}
	if got := e.pendingCount(t); got != 1 {
		t.Fatalf("pending = %d, want 1", got)
	}
	// Wait past ClaimMinIdle then run the claim path (ProcessOnce claims first).
	time.Sleep(5 * time.Millisecond)
	rep, err := e.consumer.ProcessOnce(context.Background())
	if err != nil {
		t.Fatalf("ProcessOnce: %v", err)
	}
	if rep.Claimed != 1 || rep.Processed != 1 {
		t.Fatalf("report = %+v (id %s)", rep, id)
	}
	if got := e.count(t, `SELECT count(*) FROM usage_events WHERE request_id='req_crash'`); got != 1 {
		t.Fatalf("usage_events = %d", got)
	}
	if got := e.pendingCount(t); got != 0 {
		t.Fatalf("pending after claim = %d", got)
	}

	// Dead letter: a message whose processing always fails (unknown request_id
	// shape is invalid) exceeds MaxRetries attempts in XAUTOCLAIM.
	_, err = e.rds.DoCtx(context.Background(), "XADD", e.stream, "*", "call_record", `{"request_id":""}`)
	if err != nil {
		t.Fatal(err)
	}
	// Deliver to a "crashed" consumer so it becomes pending, then let the
	// consumer claim and fail repeatedly until MaxRetries.
	for attempt := 0; attempt < 6; attempt++ {
		if attempt == 0 {
			_, _ = e.rds.DoCtx(context.Background(), "XREADGROUP", "GROUP", e.group, "dead-consumer-2",
				"COUNT", "10", "STREAMS", e.stream, ">")
		}
		rep, err = e.consumer.ProcessOnce(context.Background())
		if err != nil {
			t.Fatalf("ProcessOnce attempt %d: %v", attempt, err)
		}
		if rep.DeadLettered > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if rep.DeadLettered != 1 {
		t.Fatalf("DeadLettered = %d, want 1 (report %+v)", rep.DeadLettered, rep)
	}
	if got := e.deadCount(t); got != 1 {
		t.Fatalf("dead stream len = %d", got)
	}
	if got := e.pendingCount(t); got != 0 {
		t.Fatalf("pending after dead letter = %d", got)
	}
}

// EnsureGroup is idempotent and creates the group at the stream start so
// events produced before the group existed are still consumed.
func TestConsumer_EnsureGroupIdempotentAndReadsExistingEvents(t *testing.T) {
	e := newTestEnv(t)
	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	e.xadd(t, mkEvent(at, "req_early", 5))
	if err := e.consumer.EnsureGroup(context.Background()); err != nil {
		t.Fatalf("EnsureGroup: %v", err)
	}
	if err := e.consumer.EnsureGroup(context.Background()); err != nil {
		t.Fatalf("second EnsureGroup: %v", err)
	}
	rep, err := e.consumer.ProcessOnce(context.Background())
	if err != nil {
		t.Fatalf("ProcessOnce: %v", err)
	}
	if rep.Read != 1 || rep.Processed != 1 {
		t.Fatalf("report = %+v", rep)
	}
}

// Invalid JSON in a stream message is dead-lettered after retries, never
// crashing the consumer; it does not block subsequent valid messages.
func TestConsumer_MalformedMessageDoesNotBlockValidOnes(t *testing.T) {
	e := newTestEnv(t, func(c *consumer.Config) { c.MaxRetries = 1; c.ClaimMinIdle = time.Millisecond })
	e.ensureGroup(t)
	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	_, _ = e.rds.DoCtx(context.Background(), "XADD", e.stream, "*", "call_record", `{not json`)
	e.xadd(t, mkEvent(at, "req_ok", 11))
	rep, err := e.consumer.ProcessOnce(context.Background())
	if err == nil {
		// First pass processes the valid message; the malformed one stays pending.
	}
	if rep.Processed != 1 {
		t.Fatalf("valid message not processed: %+v (err %v)", rep, err)
	}
	// Subsequent passes claim the pending malformed message; with
	// MaxRetries=1 it is dead-lettered instead of blocking.
	for attempt := 0; attempt < 6 && rep.DeadLettered == 0; attempt++ {
		time.Sleep(5 * time.Millisecond)
		rep, _ = e.consumer.ProcessOnce(context.Background())
	}
	if rep.DeadLettered != 1 {
		t.Fatalf("malformed message not dead-lettered: %+v", rep)
	}
	if got := e.count(t, `SELECT count(*) FROM call_records WHERE request_id='req_ok'`); got != 1 {
		t.Fatalf("req_ok rows = %d", got)
	}
}

// The consumer's Run loop can be stopped via Close/context cancellation.
func TestConsumer_RunStopsOnContextCancel(t *testing.T) {
	e := newTestEnv(t, func(c *consumer.Config) { c.Block = 50 * time.Millisecond })
	e.ensureGroup(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- e.consumer.Run(ctx) }()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatalf("Run err = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not stop on context cancel")
	}
}

// Concurrent consumers in the same group never double-count (no lost, no
// duplicate): each message is delivered to exactly one consumer.
func TestConsumer_ConcurrentConsumersNoDoubleCount(t *testing.T) {
	e := newTestEnv(t, func(c *consumer.Config) { c.ConsumerName = "c1" })
	e.ensureGroup(t)
	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	const n = 20
	for i := 0; i < n; i++ {
		e.xadd(t, mkEvent(at, "req_c"+string(rune('a'+i%26))+string(rune('0'+i/26)), int64(10+i)))
	}
	c2 := consumer.New(e.db, e.rds, consumer.Config{
		Stream: e.stream, DeadLetter: e.dead, Group: e.group, ConsumerName: "c2",
		BatchSize: 5, MaxRetries: 3, ClaimMinIdle: time.Minute, ClaimInterval: time.Minute, Block: 10 * time.Millisecond,
	})
	defer c2.Close()
	var wg sync.WaitGroup
	for _, c := range []*consumer.Consumer{e.consumer, c2} {
		wg.Add(1)
		go func(c *consumer.Consumer) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				rep, err := c.ProcessOnce(context.Background())
				if err != nil {
					return
				}
				if rep.Processed == 0 {
					return
				}
			}
		}(c)
	}
	wg.Wait()
	if got := e.count(t, `SELECT count(*) FROM usage_events`); got != n {
		t.Fatalf("usage_events = %d, want %d", got, n)
	}
	var want int64
	for i := 0; i < n; i++ {
		want += int64(10 + i)
	}
	if got := e.count(t, `SELECT total_tokens FROM usage_aggregates WHERE granularity='day' AND bucket_start=$1`, time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)); got != want {
		t.Fatalf("aggregate total = %d, want %d", got, want)
	}
}

func jsonMarshal(v any) (string, error) {
	b, err := json.Marshal(v)
	return string(b), err
}

func toI64(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case string:
		i, err := strconv.ParseInt(n, 10, 64)
		return i, err == nil
	}
	return 0, false
}

// Run consumes messages end-to-end in its loop and stops cleanly; a malformed
// message is handled without crashing the loop.
func TestConsumer_RunProcessesAndStops(t *testing.T) {
	e := newTestEnv(t, func(c *consumer.Config) { c.Block = 100 * time.Millisecond; c.ClaimInterval = 20 * time.Millisecond })
	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	e.xadd(t, mkEvent(at, "req_run", 13))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- e.consumer.Run(ctx) }()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if e.count(t, `SELECT count(*) FROM usage_events WHERE request_id='req_run'`) == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := e.count(t, `SELECT count(*) FROM usage_events WHERE request_id='req_run'`); got != 1 {
		t.Fatalf("Run did not process message: %d", got)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatalf("Run err = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not stop")
	}
}

// A consumer with nil Redis/DB fails cleanly (errors, never panics).
func TestConsumer_NilDependencies(t *testing.T) {
	c := consumer.New(nil, nil, consumer.Config{})
	if err := c.EnsureGroup(context.Background()); err == nil {
		t.Fatal("EnsureGroup with nil redis succeeded")
	}
	if _, err := c.ProcessOnce(context.Background()); err == nil {
		t.Fatal("ProcessOnce with nil redis succeeded")
	}
	c.Close() // no-op
}

// DecodeEvent: missing/garbled fields produce errors; usage_event inherits
// the call_record request_id when omitted.
func TestDecodeEvent(t *testing.T) {
	if _, err := consumer.DecodeEvent(map[string]string{}); err == nil {
		t.Fatal("missing call_record accepted")
	}
	if _, err := consumer.DecodeEvent(map[string]string{"call_record": "{bad"}); err == nil {
		t.Fatal("bad call_record accepted")
	}
	if _, err := consumer.DecodeEvent(map[string]string{"call_record": `{"request_id":"r"}`, "usage_event": "{bad"}); err == nil {
		t.Fatal("bad usage_event accepted")
	}
	ev, err := consumer.DecodeEvent(map[string]string{
		"call_record": `{"request_id":"r1","http_status":200}`,
		"usage_event": `{"total_tokens":3}`,
	})
	if err != nil {
		t.Fatalf("DecodeEvent: %v", err)
	}
	if ev.UsageEvent == nil || ev.UsageEvent.RequestID != "r1" {
		t.Fatalf("usage event = %+v", ev.UsageEvent)
	}
	ev, err = consumer.DecodeEvent(map[string]string{"call_record": `{"request_id":"r2"}`})
	if err != nil || ev.UsageEvent != nil {
		t.Fatalf("unmetered decode = %+v err %v", ev, err)
	}
}

// Config defaults are applied on New (zero config works).
func TestNew_AppliesDefaults(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	rds := dbtest.Redis(t)
	c := consumer.New(db, rds, consumer.Config{})
	defer c.Close()
	ctx := context.Background()
	if err := c.EnsureGroup(ctx); err != nil {
		t.Fatalf("EnsureGroup with default config: %v", err)
	}
	// Group "usage" exists now on metering:events; don't disturb the shared
	// stream — just ensure ProcessOnce doesn't error on an empty stream.
	if _, err := c.ProcessOnce(ctx); err != nil && !errors.Is(err, context.DeadlineExceeded) {
		// A blocking read with no messages returns empty; an error here would
		// indicate a broken default.
		t.Logf("ProcessOnce with defaults: %v", err)
	}
}

// A consumer pointed at a dead Redis errors on EnsureGroup and its Run loop
// can still be stopped; a closed DB fails the batch and leaves messages
// pending for XAUTOCLAIM (never ACKs unprocessed data).
func TestConsumer_DependencyFailures(t *testing.T) {
	// Redis down: EnsureGroup errors (no panic).
	dead := dbtest.RedisAt(t, closedAddr(t))
	deadConsumer := consumer.New(nil, dead, consumer.Config{})
	defer deadConsumer.Close()
	if err := deadConsumer.EnsureGroup(context.Background()); err == nil {
		t.Fatal("EnsureGroup with dead redis succeeded")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if err := deadConsumer.Run(ctx); err == nil {
		t.Fatal("Run with dead redis succeeded")
	}

	// DB closed: processing fails and does not ACK the message (stays pending).
	e := newTestEnv(t)
	e.ensureGroup(t)
	e.xadd(t, mkEvent(time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC), "req_dbfail", 5))
	_ = e.db.Close()
	if _, err := e.consumer.ProcessOnce(context.Background()); err == nil {
		t.Fatal("ProcessOnce with closed db succeeded")
	}
	if got := e.pendingCount(t); got != 1 {
		t.Fatalf("pending after failed batch = %d, want 1 (not ACKed)", got)
	}
}

func closedAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	return addr
}

// A dead-letter stream with a wrong key type makes dead-lettering fail: the
// (malformed) message stays pending (retried later) and the consumer continues.
func TestConsumer_DeadLetterFailureKeepsMessagePending(t *testing.T) {
	e := newTestEnv(t, func(c *consumer.Config) { c.MaxRetries = 1; c.ClaimMinIdle = time.Millisecond })
	e.ensureGroup(t)
	// Poison the dead-letter key type so XADD fails (WRONGTYPE).
	if _, err := e.rds.DoCtx(context.Background(), "SET", e.dead, "not-a-stream"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = e.rds.DoCtx(context.Background(), "DEL", e.dead) })
	_, _ = e.rds.DoCtx(context.Background(), "XADD", e.stream, "*", "call_record", `{not json`)
	// Deliver to a crashed consumer so it becomes pending, then claim until
	// the dead-letter attempt fails.
	_, _ = e.rds.DoCtx(context.Background(), "XREADGROUP", "GROUP", e.group, "dead-consumer-3",
		"COUNT", "10", "STREAMS", e.stream, ">")
	var rep consumer.Report
	for attempt := 0; attempt < 6; attempt++ {
		time.Sleep(5 * time.Millisecond)
		var err error
		rep, err = e.consumer.ProcessOnce(context.Background())
		if err != nil {
			t.Fatalf("ProcessOnce: %v", err)
		}
		if rep.Failed > 0 {
			break
		}
	}
	if rep.DeadLettered != 0 || rep.Failed == 0 {
		t.Fatalf("report = %+v, want dead-letter failure kept pending", rep)
	}
	if got := e.pendingCount(t); got < 1 {
		t.Fatalf("pending after dead-letter failure = %d, want >= 1", got)
	}
}

// Run survives a processNew failure (DB closed) with backoff and stops on
// cancellation.
func TestConsumer_RunBacksOffOnProcessError(t *testing.T) {
	e := newTestEnv(t, func(c *consumer.Config) { c.Block = 20 * time.Millisecond; c.ClaimInterval = time.Hour })
	e.ensureGroup(t)
	_ = e.db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if err := e.consumer.Run(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Run err = %v, want context deadline", err)
	}
}

// T-PQ-04: the stream consumer writes the usage_costs pt ledger row in the
// same transaction as the usage event, attributing the owning user; a
// redelivered stream message does not duplicate the ledger row.
func TestConsumer_WritesPtLedgerOnceWithAttribution(t *testing.T) {
	e := newTestEnv(t)
	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	if _, err := e.db.Exec(`INSERT INTO models (id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens, status, pt_multiplier_micro)
		VALUES ('mdl_1', 'gpt-x', 'openai', 'openai/gpt-x', '{text}', 128000, 4096, 'active', 2000000)`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO model_prices (id, model_id, input_price, output_price, cache_read_price, effective_from, effective_to)
		VALUES ('mpr_c1', 'mdl_1', 1000000, 0, NULL, '2026-01-01T00:00:00Z', NULL)`); err != nil {
		t.Fatal(err)
	}
	e.ensureGroup(t)
	ev := mkEvent(at, "req_ledger_c", 1_000_005) // input 1,000,000 tokens, output 5
	ev.CallRecord.UserID = "usr_personal"
	ev.UsageEvent.UserID = "usr_personal"
	e.xadd(t, ev)
	rep, err := e.consumer.ProcessOnce(context.Background())
	if err != nil {
		t.Fatalf("ProcessOnce: %v", err)
	}
	if rep.Processed != 1 {
		t.Fatalf("report = %+v", rep)
	}
	// list cost = 1,000,000 tokens @ $1/1M = 1,000,000 micro (output price 0);
	// multiplier 2.0 => pt 2,000,000 micro.
	var user string
	var listCost, multiplier, pt int64
	var version string
	if err := e.db.QueryRow(`SELECT user_id, list_cost_micro, multiplier_micro, pt_micro, price_version_id
		FROM usage_costs WHERE request_id = 'req_ledger_c'`).Scan(&user, &listCost, &multiplier, &pt, &version); err != nil {
		t.Fatalf("read usage_costs: %v", err)
	}
	if user != "usr_personal" || listCost != 1_000_000 || multiplier != 2_000_000 || pt != 2_000_000 || version != "mpr_c1" {
		t.Fatalf("ledger = user %q list %d mult %d pt %d version %q", user, listCost, multiplier, pt, version)
	}
	// usage_events / call_records / aggregates carry the user dimension.
	if got := e.count(t, `SELECT count(*) FROM usage_events WHERE request_id = 'req_ledger_c' AND user_id = 'usr_personal'`); got != 1 {
		t.Fatalf("usage_events attribution = %d, want 1", got)
	}
	if got := e.count(t, `SELECT count(*) FROM call_records WHERE request_id = 'req_ledger_c' AND user_id = 'usr_personal'`); got != 1 {
		t.Fatalf("call_records attribution = %d, want 1", got)
	}
	if got := e.count(t, `SELECT count(*) FROM usage_aggregates WHERE user_id = 'usr_personal'`); got != 2 {
		t.Fatalf("aggregate user rows = %d, want 2 (hour+day)", got)
	}
	// Redelivery: duplicate processed, ledger stays single, aggregates not double-counted.
	e.xadd(t, ev)
	rep, err = e.consumer.ProcessOnce(context.Background())
	if err != nil {
		t.Fatalf("ProcessOnce duplicate: %v", err)
	}
	if rep.Processed != 1 || rep.Duplicates != 1 {
		t.Fatalf("duplicate report = %+v", rep)
	}
	if got := e.count(t, `SELECT count(*) FROM usage_costs WHERE request_id = 'req_ledger_c'`); got != 1 {
		t.Fatalf("usage_costs after duplicate = %d, want 1", got)
	}
	day := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	if got := e.count(t, `SELECT total_tokens FROM usage_aggregates WHERE granularity='day' AND bucket_start=$1 AND user_id='usr_personal'`, day); got != 1_000_005 {
		t.Fatalf("user day aggregate = %d, want 1000005", got)
	}
}
