// Package metering defines the metering event shared between the gateway
// (producer) and the usage consumer (IMP-12), plus the basic Redis Stream
// enqueuer (docs/architecture/data-plane-gateway.md §6, ADR-0011,
// docs/data/metering-model.md §4-§5).
//
// A metering Event carries a CallRecord (always, for every authenticated
// request) and an optional UsageEvent (only when the call is metered: success
// or interrupted after generation started). Fields mirror the call_records /
// usage_events table columns so the consumer can insert them directly.
//
// Events are XADDed to the Redis Stream `metering:events` with two fields:
// `call_record` and `usage_event` (omitted for unmetered calls), each a JSON
// object. Metering must never fail a request: enqueue errors are logged by the
// caller (IMP-12 adds PG direct-write and disk spool fallbacks).
package metering

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/zeromicro/go-zero/core/stores/redis"
)

// StreamName is the Redis Stream carrying metering events (ADR-0011).
const StreamName = "metering:events"

// Status values for UsageEvent.Status.
const (
	StatusSuccess     = "success"
	StatusInterrupted = "interrupted"
)

// UsageNote values recorded on CallRecord.UsageNote.
const (
	// NotePreflightRejected marks a platform-side rejection before any
	// upstream call: not metered.
	NotePreflightRejected = "preflight_rejected"
	// NoteUsageMissingInterrupted marks an estimated usage value (upstream did
	// not return usage).
	NoteUsageMissingInterrupted = "usage_missing_interrupted"
)

// UsageEvent is the immutable metered usage record (usage_events table,
// docs/data/metering-model.md §4.1). UserID is set only for Personal API Key
// calls (the owning user); Project API Key calls leave it empty (NULL).
// EventTime selects the ModelPrice version written to the usage_costs pt
// ledger. PTMultiplierMicro carries the pt multiplier snapshot resolved by the
// gateway at request start (the same catalog snapshot used for the personal
// quota reservation/release); it is optional so an explicit 0 (不扣预算模型)
// is distinguishable from an absent field (older gateway / synthetic event,
// where the ledger falls back to the model's current multiplier).
type UsageEvent struct {
	RequestID         string          `json:"request_id"`
	OrgID             string          `json:"org_id"`
	ProjectID         string          `json:"project_id"`
	APIKeyID          string          `json:"api_key_id"`
	UserID            string          `json:"user_id,omitempty"`
	ModelID           string          `json:"model_id"`
	ModelName         string          `json:"model_name"`
	InputTokens       int64           `json:"input_tokens"`
	OutputTokens      int64           `json:"output_tokens"`
	CacheReadTokens   int64           `json:"cache_read_tokens"`
	TotalTokens       int64           `json:"total_tokens"`
	Estimated         bool            `json:"estimated"`
	Status            string          `json:"status"`
	UpstreamUsage     json.RawMessage `json:"upstream_usage,omitempty"`
	PTMultiplierMicro *int64          `json:"pt_multiplier_micro,omitempty"`
	EventTime         time.Time       `json:"event_time"`
}

// TokenSnapshot is the token summary copied onto CallRecord.TokenSnapshot
// (same values as the paired UsageEvent).
type TokenSnapshot struct {
	InputTokens     int64 `json:"input_tokens"`
	OutputTokens    int64 `json:"output_tokens"`
	CacheReadTokens int64 `json:"cache_read_tokens"`
	TotalTokens     int64 `json:"total_tokens"`
	Estimated       bool  `json:"estimated"`
}

// CallRecord is the per-request call detail record (call_records table,
// docs/data/metering-model.md §4.2). UserID is set only for Personal API Key
// calls (the owning user); Project API Key calls leave it empty (NULL).
type CallRecord struct {
	RequestID         string          `json:"request_id"`
	OrgID             string          `json:"org_id"`
	ProjectID         string          `json:"project_id"`
	APIKeyID          string          `json:"api_key_id"`
	UserID            string          `json:"user_id,omitempty"`
	ClientRequestID   *string         `json:"client_request_id,omitempty"`
	UpstreamRequestID *string         `json:"upstream_request_id,omitempty"`
	Endpoint          string          `json:"endpoint"`
	Stream            bool            `json:"stream"`
	Model             *string         `json:"model,omitempty"`
	HTTPStatus        int             `json:"http_status"`
	ErrorCode         *string         `json:"error_code,omitempty"`
	ErrorMessage      *string         `json:"error_message,omitempty"`
	LatencyMs         int             `json:"latency_ms"`
	TTFTMs            *int            `json:"ttft_ms,omitempty"`
	Metered           bool            `json:"metered"`
	UsageNote         *string         `json:"usage_note,omitempty"`
	TokenSnapshot     *TokenSnapshot  `json:"token_snapshot,omitempty"`
	UpstreamError     json.RawMessage `json:"upstream_error,omitempty"`
	RecordedAt        time.Time       `json:"recorded_at"`
}

// Event is one metering payload: the call record and its optional usage
// event.
type Event struct {
	CallRecord CallRecord  `json:"call_record"`
	UsageEvent *UsageEvent `json:"usage_event,omitempty"`
}

// Enqueuer delivers a metering Event. Implementations must be non-blocking
// with respect to request success (the caller logs errors).
type Enqueuer interface {
	Enqueue(ctx context.Context, ev Event) error
}

// ErrNoRedis is returned when a RedisEnqueuer has no Redis store configured.
var ErrNoRedis = errors.New("metering: no redis store configured")

// RedisEnqueuer XADDs events to the metering:events Redis Stream.
type RedisEnqueuer struct {
	rds    *redis.Redis
	stream string
	maxLen int64
}

// NewRedisEnqueuer returns a Redis Stream enqueuer. stream defaults to
// StreamName; maxLen > 0 adds an approximate MAXLEN trim.
func NewRedisEnqueuer(rds *redis.Redis, stream string, maxLen int64) *RedisEnqueuer {
	if stream == "" {
		stream = StreamName
	}
	return &RedisEnqueuer{rds: rds, stream: stream, maxLen: maxLen}
}

// Enqueue implements Enqueuer.
func (e *RedisEnqueuer) Enqueue(ctx context.Context, ev Event) error {
	if e == nil || e.rds == nil {
		return ErrNoRedis
	}
	cr, err := json.Marshal(ev.CallRecord)
	if err != nil {
		return err
	}
	args := make([]any, 0, 16)
	args = append(args, "XADD", e.stream)
	if e.maxLen > 0 {
		args = append(args, "MAXLEN", "~", e.maxLen)
	}
	args = append(args, "*", "call_record", string(cr))
	if ev.UsageEvent != nil {
		ue, err := json.Marshal(ev.UsageEvent)
		if err != nil {
			return err
		}
		args = append(args, "usage_event", string(ue))
	}
	_, err = e.rds.DoCtx(ctx, args...)
	return err
}

// NoopEnqueuer discards events (tests / disabled metering).
type NoopEnqueuer struct{}

// Enqueue implements Enqueuer.
func (NoopEnqueuer) Enqueue(context.Context, Event) error { return nil }
