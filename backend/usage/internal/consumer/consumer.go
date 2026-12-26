// Package consumer implements the G4 metering consumer (IMP-12,
// docs/architecture/data-plane-gateway.md §6, ADR-0011,
// docs/data/metering-model.md §5):
//
//   - consumer group `usage` on the `metering:events` Redis Stream;
//   - batch XREADGROUP on a dedicated blocking connection node
//     (redis.CreateBlockingNode);
//   - one transaction per batch: claim request_id in usage_event_keys /
//     call_record_keys (ON CONFLICT DO NOTHING), insert detail rows and
//     increment usage_aggregates only when the insert succeeded;
//   - XACK after the transaction commits;
//   - XAUTOCLAIM reclaims pending messages left by crashed consumers; a
//     message whose delivery count exceeds MaxRetries is moved to the
//     dead-letter stream and ACKed (alerting via the Observer);
//   - duplicate deliveries are counted; same request_id with a different
//     payload keeps the first payload and alerts (payload_mismatch).
package consumer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/poorCode/sass-platform/backend/internal/metering"
	"github.com/poorCode/sass-platform/backend/internal/otelx"
	"github.com/zeromicro/go-zero/core/logc"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// Config configures the metering consumer.
type Config struct {
	// Stream is the Redis Stream name (default metering:events).
	Stream string
	// DeadLetter is the dead-letter stream name (default metering:dead).
	DeadLetter string
	// Group is the consumer group name (default usage).
	Group string
	// ConsumerName identifies this replica in the group.
	ConsumerName string
	// BatchSize is the XREADGROUP/XAUTOCLAIM count (default 100).
	BatchSize int64
	// MaxRetries is how many deliveries a message may have before it is
	// dead-lettered (default 5).
	MaxRetries int
	// ClaimMinIdle is the minimum idle time before XAUTOCLAIM reclaims a
	// pending message (default 60s).
	ClaimMinIdle time.Duration
	// ClaimInterval is how often the Run loop runs XAUTOCLAIM (default 30s).
	ClaimInterval time.Duration
	// Block is the XREADGROUP blocking wait (default 5s).
	Block time.Duration
	// Observer receives metering signals for metrics/alerting.
	Observer metering.Observer
}

func (c *Config) applyDefaults() {
	if c.Stream == "" {
		c.Stream = metering.StreamName
	}
	if c.DeadLetter == "" {
		c.DeadLetter = "metering:dead"
	}
	if c.Group == "" {
		c.Group = "usage"
	}
	if c.ConsumerName == "" {
		c.ConsumerName = "usage-1"
	}
	if c.BatchSize <= 0 {
		c.BatchSize = 100
	}
	if c.MaxRetries <= 0 {
		c.MaxRetries = 5
	}
	if c.ClaimMinIdle <= 0 {
		c.ClaimMinIdle = 60 * time.Second
	}
	if c.ClaimInterval <= 0 {
		c.ClaimInterval = 30 * time.Second
	}
	if c.Block <= 0 {
		c.Block = 5 * time.Second
	}
	if c.Observer == nil {
		c.Observer = metering.NoopObserver{}
	}
}

// Report summarises one ProcessOnce run.
type Report struct {
	// Read is the number of new messages delivered by XREADGROUP.
	Read int
	// Claimed is the number of pending messages reclaimed by XAUTOCLAIM.
	Claimed int
	// Processed is the number of messages whose transaction committed.
	Processed int
	// Duplicates is the number of messages dropped as already recorded.
	Duplicates int
	// PayloadMismatch is the number of duplicates whose payload differed
	// from the stored one (first kept).
	PayloadMismatch int
	// DeadLettered is the number of messages moved to the dead-letter stream.
	DeadLettered int
	// Failed is the number of messages/batches left pending after an error.
	Failed int
}

// Consumer is the metering stream consumer. It is safe for concurrent use by
// one runner; multiple replicas each get their own Consumer and the consumer
// group distributes messages.
type Consumer struct {
	db      *sql.DB
	rds     *redis.Redis
	cfg     Config
	writer  *metering.PGWriter
	node    redis.ClosableNode
	nodeErr error
}

// New builds a Consumer. The blocking connection node is created lazily on
// first use so New never fails; a later error is returned by EnsureGroup/Run.
func New(db *sql.DB, rds *redis.Redis, cfg Config) *Consumer {
	cfg.applyDefaults()
	return &Consumer{db: db, rds: rds, cfg: cfg, writer: metering.NewPGWriter()}
}

// Close releases the blocking connection node.
func (c *Consumer) Close() {
	if c.node != nil {
		c.node.Close()
		c.node = nil
	}
}

func (c *Consumer) blockingNode() (redis.RedisNode, error) {
	if c.node != nil {
		return c.node, nil
	}
	if c.nodeErr != nil {
		return nil, c.nodeErr
	}
	if c.rds == nil {
		c.nodeErr = errors.New("consumer: nil redis")
		return nil, c.nodeErr
	}
	node, err := redis.CreateBlockingNode(c.rds)
	if err != nil {
		c.nodeErr = fmt.Errorf("consumer: create blocking node: %w", err)
		return nil, c.nodeErr
	}
	c.node = node
	return node, nil
}

// EnsureGroup creates the consumer group at the stream start if missing
// (idempotent; MKSTREAM creates the stream when absent so events produced
// before the first consumer starts are not lost).
func (c *Consumer) EnsureGroup(ctx context.Context) error {
	if c.rds == nil {
		return errors.New("consumer: nil redis")
	}
	_, err := c.rds.XGroupCreateMkStreamCtx(ctx, c.cfg.Stream, c.cfg.Group, "0")
	if err != nil && !strings.Contains(err.Error(), "BUSYGROUP") {
		return fmt.Errorf("consumer: create group %s: %w", c.cfg.Group, err)
	}
	return nil
}

// Run processes messages until ctx is cancelled. It ensures the group first,
// then loops: XREADGROUP with Block, periodic XAUTOCLAIM, backoff on errors.
func (c *Consumer) Run(ctx context.Context) error {
	if err := c.EnsureGroup(ctx); err != nil {
		return err
	}
	lastClaim := time.Time{}
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		now := time.Now()
		if now.Sub(lastClaim) >= c.cfg.ClaimInterval {
			if _, err := c.claim(ctx); err != nil && ctx.Err() == nil {
				c.signal(metering.SignalConsumerError, "", err.Error())
				logc.Errorw(ctx, "usage consumer: XAUTOCLAIM failed", logc.Field("error", err))
				sleepCtx(ctx, time.Second)
				continue
			}
			lastClaim = now
		}
		rep, err := c.processNew(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			c.signal(metering.SignalConsumerError, "", err.Error())
			logc.Errorw(ctx, "usage consumer: process batch failed", logc.Field("error", err))
			sleepCtx(ctx, time.Second)
			continue
		}
		_ = rep
	}
}

// ProcessOnce runs one claim pass followed by one new-message read pass and
// returns the combined report. The scheduled Run loop calls it repeatedly;
// tests call it directly with an injected group/stream.
func (c *Consumer) ProcessOnce(ctx context.Context) (Report, error) {
	if err := c.EnsureGroup(ctx); err != nil {
		return Report{}, err
	}
	claimRep, err := c.claim(ctx)
	rep := claimRep
	if err != nil {
		return rep, err
	}
	newRep, err := c.processNew(ctx)
	rep.Read = newRep.Read
	rep.Processed += newRep.Processed
	rep.Duplicates += newRep.Duplicates
	rep.PayloadMismatch += newRep.PayloadMismatch
	rep.DeadLettered += newRep.DeadLettered
	rep.Failed += newRep.Failed
	return rep, err
}

type streamMsg struct {
	id     string
	fields map[string]string
}

// claim reclaims pending messages idle longer than ClaimMinIdle using
// XAUTOCLAIM and processes them (dead-lettering messages over MaxRetries).
func (c *Consumer) claim(ctx context.Context) (Report, error) {
	var rep Report
	if c.rds == nil {
		return rep, errors.New("consumer: nil redis")
	}
	start := "0-0"
	for {
		v, err := c.rds.DoCtx(ctx, "XAUTOCLAIM", c.cfg.Stream, c.cfg.Group, c.cfg.ConsumerName,
			c.cfg.ClaimMinIdle.Milliseconds(), start, "COUNT", c.cfg.BatchSize)
		if err != nil {
			if strings.Contains(err.Error(), "NOGROUP") {
				if eerr := c.EnsureGroup(ctx); eerr != nil {
					return rep, eerr
				}
				return rep, nil
			}
			return rep, fmt.Errorf("consumer: XAUTOCLAIM: %w", err)
		}
		next, msgs := parseXAutoClaim(v)
		if len(msgs) == 0 {
			break
		}
		rep.Claimed += len(msgs)
		msgs = c.claimOrDeadLetter(ctx, msgs, &rep)
		if len(msgs) > 0 {
			if err := c.processMessages(ctx, msgs, &rep); err != nil {
				return rep, err
			}
		}
		if next == "" || next == "0-0" {
			break
		}
		start = next
	}
	return rep, nil
}

// parseXAutoClaim extracts the next cursor and messages from the raw
// XAUTOCLAIM reply (array: [next-start, entries, deleted-ids?]).
func parseXAutoClaim(v any) (string, []streamMsg) {
	arr, ok := v.([]any)
	if !ok || len(arr) < 2 {
		return "0-0", nil
	}
	next, _ := arr[0].(string)
	entries, _ := arr[1].([]any)
	var out []streamMsg
	for _, e := range entries {
		parts, ok := e.([]any)
		if !ok || len(parts) < 2 {
			continue
		}
		id, _ := parts[0].(string)
		fields := decodeFields(parts[1])
		out = append(out, streamMsg{id: id, fields: fields})
	}
	return next, out
}

// claimOrDeadLetter checks each claimed message's delivery count: messages
// whose delivery count exceeds MaxRetries are dead-lettered and ACKed; the
// rest are returned for processing.
func (c *Consumer) claimOrDeadLetter(ctx context.Context, msgs []streamMsg, rep *Report) []streamMsg {
	var keep []streamMsg
	for _, m := range msgs {
		count := c.deliveryCount(ctx, m.id)
		if c.cfg.MaxRetries > 0 && count > c.cfg.MaxRetries {
			if err := c.deadLetter(ctx, m, fmt.Sprintf("delivery count %d exceeds max retries %d", count, c.cfg.MaxRetries)); err != nil {
				logc.Errorw(ctx, "usage consumer: dead-letter failed", logc.Field("id", m.id), logc.Field("error", err))
				rep.Failed++
				keep = append(keep, m)
				continue
			}
			rep.DeadLettered++
			if _, err := c.rds.XAckCtx(ctx, c.cfg.Stream, c.cfg.Group, m.id); err != nil {
				logc.Errorw(ctx, "usage consumer: XACK after dead-letter failed", logc.Field("id", m.id), logc.Field("error", err))
			}
			continue
		}
		keep = append(keep, m)
	}
	return keep
}

// deliveryCount returns the pending delivery count of id via XPENDING
// (0 when the id is not pending).
func (c *Consumer) deliveryCount(ctx context.Context, id string) int {
	if c.rds == nil {
		return 0
	}
	v, err := c.rds.DoCtx(ctx, "XPENDING", c.cfg.Stream, c.cfg.Group, id, id, 1)
	if err != nil {
		return 0
	}
	arr, ok := v.([]any)
	if !ok || len(arr) == 0 {
		return 0
	}
	entry, ok := arr[0].([]any)
	if !ok || len(entry) < 4 {
		return 0
	}
	// XPENDING extended row: [id, consumer, idle_ms, delivery_count].
	switch n := entry[3].(type) {
	case int64:
		return int(n)
	case string:
		i, _ := strconv.Atoi(n)
		return i
	case []byte:
		i, _ := strconv.Atoi(string(n))
		return i
	}
	return 0
}

func (c *Consumer) deadLetter(ctx context.Context, m streamMsg, reason string) error {
	args := make([]any, 0, 8+len(m.fields)*2)
	args = append(args, "XADD", c.cfg.DeadLetter, "*", "original_id", m.id, "reason", reason)
	for k, v := range m.fields {
		args = append(args, k, v)
	}
	if _, err := c.rds.DoCtx(ctx, args...); err != nil {
		return err
	}
	c.signal(metering.SignalDeadLetter, extractRequestID(m.fields), reason)
	logc.Errorw(ctx, "usage consumer: message moved to dead-letter stream",
		logc.Field("id", m.id), logc.Field("reason", reason))
	return nil
}

// processNew reads up to BatchSize new messages with XREADGROUP on the
// blocking node and processes them.
func (c *Consumer) processNew(ctx context.Context) (Report, error) {
	var rep Report
	node, err := c.blockingNode()
	if err != nil {
		return rep, err
	}
	streams, err := c.rds.XReadGroupCtx(ctx, node, c.cfg.Group, c.cfg.ConsumerName,
		c.cfg.BatchSize, c.cfg.Block, false, c.cfg.Stream, ">")
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "i/o timeout") {
			// Block timeout with no messages is not an error.
			return rep, nil
		}
		if strings.Contains(err.Error(), "NOGROUP") {
			if eerr := c.EnsureGroup(ctx); eerr != nil {
				return rep, eerr
			}
			return rep, nil
		}
		// go-redis returns redis.Nil for a blocking read that times out.
		if err.Error() == "redis: nil" {
			return rep, nil
		}
		return rep, fmt.Errorf("consumer: XREADGROUP: %w", err)
	}
	var msgs []streamMsg
	for _, s := range streams {
		for _, m := range s.Messages {
			fields := make(map[string]string, len(m.Values))
			for k, v := range m.Values {
				fields[k] = fmt.Sprint(v)
			}
			msgs = append(msgs, streamMsg{id: m.ID, fields: fields})
		}
	}
	rep.Read = len(msgs)
	if len(msgs) == 0 {
		return rep, nil
	}
	return rep, c.processMessages(ctx, msgs, &rep)
}

// processMessages parses messages and writes all valid events of the batch in
// one transaction, then XACKs every processed message. Messages that fail to
// parse are left pending (reclaimed later and eventually dead-lettered) and do
// not block valid messages.
func (c *Consumer) processMessages(ctx context.Context, msgs []streamMsg, rep *Report) error {
	// Trace span: one "consume" span per batch; the PG writer starts the
	// "db.insert" and "aggregate" child spans (observability.md §5).
	ctx, span := otelx.StartSpan(ctx, "consume", trace.SpanKindConsumer,
		attribute.Int("batch.size", len(msgs)))
	defer span.End()
	type pending struct {
		id string
		ev metering.Event
	}
	var valid []pending
	var events []metering.Event
	for _, m := range msgs {
		ev, err := DecodeEvent(m.fields)
		if err != nil {
			rep.Failed++
			logc.Errorw(ctx, "usage consumer: undecodable metering message",
				logc.Field("id", m.id), logc.Field("error", err))
			c.signal(metering.SignalConsumerError, extractRequestID(m.fields), err.Error())
			continue
		}
		valid = append(valid, pending{id: m.id, ev: metering.NormalizeEvent(ev)})
		events = append(events, metering.NormalizeEvent(ev))
	}
	if len(valid) == 0 {
		return nil
	}
	results, err := c.writer.WriteBatch(ctx, c.db, events)
	if err != nil {
		rep.Failed += len(valid)
		otelx.MarkFailed(ctx, "batch_write_failed")
		c.signal(metering.SignalConsumerError, "", fmt.Sprintf("batch write failed: %v", err))
		return fmt.Errorf("consumer: write batch: %w", err)
	}
	otelx.SetSpanAttr(ctx, "events.processed", len(valid))
	acked := make([]string, 0, len(valid))
	for i, p := range valid {
		res := results[i]
		rep.Processed++
		if !res.CallRecordInserted && !res.UsageEventInserted && res.Duplicate {
			rep.Duplicates++
			c.signal(metering.SignalDuplicate, p.ev.CallRecord.RequestID, "")
		}
		if res.PayloadMismatch {
			rep.PayloadMismatch++
			c.signal(metering.SignalPayloadMismatch, p.ev.CallRecord.RequestID, "")
			logc.Errorw(ctx, "usage consumer: duplicate request_id with different payload; kept first",
				logc.Field("request_id", p.ev.CallRecord.RequestID))
		}
		acked = append(acked, p.id)
	}
	if len(acked) > 0 {
		if _, err := c.rds.XAckCtx(ctx, c.cfg.Stream, c.cfg.Group, acked...); err != nil {
			// Messages stay pending; XAUTOCLAIM will redeliver and the
			// dedup registries make the replay a no-op.
			return fmt.Errorf("consumer: XACK: %w", err)
		}
	}
	return nil
}

// DecodeEvent parses a stream message's fields into a metering.Event
// (call_record required, usage_event optional).
func DecodeEvent(fields map[string]string) (metering.Event, error) {
	var ev metering.Event
	rawCR, ok := fields["call_record"]
	if !ok || rawCR == "" {
		return ev, errors.New("missing call_record field")
	}
	if err := json.Unmarshal([]byte(rawCR), &ev.CallRecord); err != nil {
		return ev, fmt.Errorf("decode call_record: %w", err)
	}
	if ev.CallRecord.RequestID == "" {
		return ev, errors.New("call_record missing request_id")
	}
	if rawUE, ok := fields["usage_event"]; ok && rawUE != "" {
		var ue metering.UsageEvent
		if err := json.Unmarshal([]byte(rawUE), &ue); err != nil {
			return ev, fmt.Errorf("decode usage_event: %w", err)
		}
		if ue.RequestID == "" {
			ue.RequestID = ev.CallRecord.RequestID
		}
		ev.UsageEvent = &ue
	}
	return ev, nil
}

func decodeFields(v any) map[string]string {
	out := map[string]string{}
	arr, ok := v.([]any)
	if !ok {
		return out
	}
	for i := 0; i+1 < len(arr); i += 2 {
		k, _ := arr[i].(string)
		switch val := arr[i+1].(type) {
		case string:
			out[k] = val
		case []byte:
			out[k] = string(val)
		default:
			out[k] = fmt.Sprint(val)
		}
	}
	return out
}

func extractRequestID(fields map[string]string) string {
	if raw, ok := fields["call_record"]; ok && raw != "" {
		var cr metering.CallRecord
		if json.Unmarshal([]byte(raw), &cr) == nil {
			return cr.RequestID
		}
	}
	return ""
}

func (c *Consumer) signal(kind metering.SignalKind, requestID, detail string) {
	c.cfg.Observer.Observe(metering.Signal{Kind: kind, RequestID: requestID, Detail: detail, Time: time.Now().UTC()})
}

func sleepCtx(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}
