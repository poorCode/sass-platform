package metering

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/otelx"
	"github.com/poorCode/sass-platform/backend/internal/ptcalc"
	"github.com/zeromicro/go-zero/core/logc"
	"go.opentelemetry.io/otel/trace"
)

// Observer receives metering signals for metrics/alerting (docs/operations/
// observability.md §4: "silent metering loss" signals must alert — XADD
// failure, spool, dead letter, duplicates/payload mismatch, reconciliation
// differences). Zero value is a no-op; implementations must be safe for
// concurrent use and non-blocking.
type Observer interface {
	// Observe records one metering signal.
	Observe(ev Signal)
}

// SignalKind classifies a metering signal.
type SignalKind string

// Signal kinds.
const (
	// SignalXAddFailed: the Redis Stream XADD failed; fallback engaged.
	SignalXAddFailed SignalKind = "xadd_failed"
	// SignalPGDirectWrite: an event was written directly to PG after XADD failed.
	SignalPGDirectWrite SignalKind = "pg_direct_write"
	// SignalPGDirectFailed: the direct PG write failed; spooling to disk.
	SignalPGDirectFailed SignalKind = "pg_direct_failed"
	// SignalSpooled: an event was written to the local disk spool.
	SignalSpooled SignalKind = "spooled"
	// SignalReplayed: a spooled event was replayed successfully.
	SignalReplayed SignalKind = "replayed"
	// SignalReplayFailed: a spool replay attempt failed.
	SignalReplayFailed SignalKind = "replay_failed"
	// SignalDuplicate: a duplicate event (same request_id) was dropped.
	SignalDuplicate SignalKind = "duplicate"
	// SignalPayloadMismatch: same request_id arrived with a different payload;
	// first payload kept.
	SignalPayloadMismatch SignalKind = "payload_mismatch"
	// SignalDeadLetter: a stream message exceeded the retry limit and was
	// moved to the dead-letter stream.
	SignalDeadLetter SignalKind = "dead_letter"
	// SignalConsumerError: an unexpected consumer error (logged/metric).
	SignalConsumerError SignalKind = "consumer_error"
	// SignalReconcileDiff: monthly quota reconciliation found a difference.
	SignalReconcileDiff SignalKind = "reconcile_diff"
	// SignalCatalogMismatch: the daily catalog probe found a mismatch.
	SignalCatalogMismatch SignalKind = "catalog_mismatch"
	// SignalRetention: retention cleanup dropped partitions / deleted rows.
	SignalRetention SignalKind = "retention"
	// SignalRebuild: daily aggregate rebuild completed.
	SignalRebuild SignalKind = "rebuild"
	// SignalUpstreamErrorScrubbed: upstream_error exceeded bounds and was
	// truncated/scrubbed (informational).
	SignalUpstreamErrorScrubbed SignalKind = "upstream_error_scrubbed"
)

// Signal is one metering observation emitted to an Observer.
type Signal struct {
	Kind      SignalKind
	RequestID string
	ProjectID string
	// OrgID / UserID identify the member for personal quota reconciliation
	// diff signals (SignalReconcileDiff from the personal dimension).
	OrgID  string
	UserID string
	Detail string
	Count  int64
	// Ratio carries a fractional value when the signal is a ratio rather than
	// a count (SignalReconcileDiff: |diff| / usage_events tokens, the alert
	// unit; Count still carries the raw token difference for logs).
	Ratio float64
	Time  time.Time
}

// ObserverFunc adapts a function to Observer.
type ObserverFunc func(Signal)

// Observe implements Observer.
func (f ObserverFunc) Observe(s Signal) { f(s) }

// NoopObserver discards signals.
type NoopObserver struct{}

// Observe implements Observer.
func (NoopObserver) Observe(Signal) {}

// PGWriter writes metering events directly to PostgreSQL using the same
// transactional idempotency contract as the stream consumer
// (docs/data/metering-model.md §5, ADR-0011):
//
//	BEGIN;
//	INSERT INTO usage_event_keys ... ON CONFLICT (request_id) DO NOTHING;
//	-- only if inserted: INSERT usage_events + usage_costs (pt ledger) +
//	-- call_records + incremental usage_aggregates (hour + day UTC buckets)
//	COMMIT;
//
// It is used both by the `usage` consumer and by the gateway's direct-write
// fallback when Redis Stream XADD fails (T-MT-04).
type PGWriter struct{}

// NewPGWriter returns a PGWriter.
func NewPGWriter() *PGWriter { return &PGWriter{} }

// WriteResult reports what one Write call did.
type WriteResult struct {
	// CallRecordInserted is true when the call record row was inserted.
	CallRecordInserted bool
	// UsageEventInserted is true when the usage event detail row was inserted
	// and the aggregates were incremented.
	UsageEventInserted bool
	// Duplicate is true when the event's request_id was already recorded.
	Duplicate bool
	// PayloadMismatch is true when the duplicate's payload differs from the
	// stored one (kept the first; the caller should alert).
	PayloadMismatch bool
}

// writeBatch processes a batch of events in one transaction (used by the
// stream consumer). It preserves per-event results in order.
func (w *PGWriter) writeBatch(ctx context.Context, tx *sql.Tx, events []Event) ([]WriteResult, error) {
	results := make([]WriteResult, 0, len(events))
	for _, ev := range events {
		res, err := w.writeTx(ctx, tx, ev)
		if err != nil {
			return results, err
		}
		results = append(results, res)
	}
	return results, nil
}

// WriteBatch writes a batch of events in one transaction (the stream consumer
// contract: batch XREADGROUP → one transaction for the batch). It returns one
// WriteResult per event in order. If any event fails the whole transaction
// rolls back and the error is returned; the caller redelivers the batch via
// XAUTOCLAIM.
func (w *PGWriter) WriteBatch(ctx context.Context, db *sql.DB, events []Event) ([]WriteResult, error) {
	if db == nil {
		return nil, errors.New("metering: nil database")
	}
	if len(events) == 0 {
		return nil, nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("metering: begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	results, err := w.writeBatch(ctx, tx, events)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("metering: commit: %w", err)
	}
	return results, nil
}

// Write writes one event in its own transaction. The caller is responsible for
// bounds on the event (see NormalizeEvent). Errors are returned for the caller
// to log/spool; a duplicate is not an error.
func (w *PGWriter) Write(ctx context.Context, db *sql.DB, ev Event) (WriteResult, error) {
	if db == nil {
		return WriteResult{}, errors.New("metering: nil database")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return WriteResult{}, fmt.Errorf("metering: begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	res, err := w.writeTx(ctx, tx, ev)
	if err != nil {
		return WriteResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return WriteResult{}, fmt.Errorf("metering: commit: %w", err)
	}
	return res, nil
}

// writeTx writes one event within tx following the dedup + detail +
// incremental aggregate contract (docs/data/metering-model.md §5).
func (w *PGWriter) writeTx(ctx context.Context, tx *sql.Tx, ev Event) (WriteResult, error) {
	var res WriteResult
	cr := ev.CallRecord
	if cr.RequestID == "" {
		return res, errors.New("metering: event missing request_id")
	}
	recAt := cr.RecordedAt.UTC()
	if recAt.IsZero() {
		recAt = time.Now().UTC()
	}

	// Span: db.insert covers the idempotency-key + call_record + usage_event
	// inserts of this event; aggregate wraps the incremental aggregate upsert.
	ctx, insertSpan := otelx.StartSpan(ctx, "db.insert", trace.SpanKindInternal)
	defer insertSpan.End()

	// 1. Claim call_record_keys (idempotency registry, unpartitioned).
	var crInserted int
	err := tx.QueryRowContext(ctx,
		`INSERT INTO call_record_keys (request_id, recorded_at) VALUES ($1, $2)
		 ON CONFLICT (request_id) DO NOTHING
		 RETURNING 1`, cr.RequestID, recAt).Scan(&crInserted)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return res, fmt.Errorf("metering: insert call_record_keys: %w", err)
	}
	if crInserted == 1 {
		res.CallRecordInserted = true
		if err := insertCallRecord(ctx, tx, cr, recAt); err != nil {
			return res, err
		}
	} else {
		res.Duplicate = true
		mismatch, err := callRecordDiffers(ctx, tx, cr)
		if err != nil {
			return res, err
		}
		if mismatch {
			res.PayloadMismatch = true
		}
	}

	// 2. UsageEvent (only when present and metered).
	if ue := ev.UsageEvent; ue != nil {
		evTime := ue.EventTime.UTC()
		if evTime.IsZero() {
			evTime = recAt
		}
		var ueInserted int
		err := tx.QueryRowContext(ctx,
			`INSERT INTO usage_event_keys (request_id, event_time) VALUES ($1, $2)
			 ON CONFLICT (request_id) DO NOTHING
			 RETURNING 1`, ue.RequestID, evTime).Scan(&ueInserted)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return res, fmt.Errorf("metering: insert usage_event_keys: %w", err)
		}
		if ueInserted == 1 {
			res.UsageEventInserted = true
			if err := insertUsageEvent(ctx, tx, ev, evTime); err != nil {
				return res, err
			}
			// pt ledger (usage_costs) in the same transaction as the usage
			// event (T-PQ-04, docs/data/metering-model.md §6).
			if err := insertUsageCost(ctx, tx, ev, evTime); err != nil {
				return res, err
			}
			// Incremental aggregates only when the event insert succeeded.
			actx, aggSpan := otelx.StartSpan(ctx, "aggregate", trace.SpanKindInternal)
			err := incrementAggregates(actx, tx, ue, evTime, eventUserID(ev))
			if err != nil {
				otelx.MarkFailed(actx, "aggregate_failed")
				aggSpan.End()
				otelx.MarkFailed(ctx, "db_insert_failed")
				return res, err
			}
			aggSpan.End()
		} else {
			mismatch, err := usageEventDiffers(ctx, tx, *ue)
			if err != nil {
				return res, err
			}
			if mismatch {
				res.PayloadMismatch = true
			}
		}
	}
	return res, nil
}

func insertCallRecord(ctx context.Context, tx *sql.Tx, cr CallRecord, recAt time.Time) error {
	var upstreamErr any
	if len(cr.UpstreamError) > 0 {
		upstreamErr = string(cr.UpstreamError)
	}
	var snapshot any
	if cr.TokenSnapshot != nil {
		b, err := json.Marshal(cr.TokenSnapshot)
		if err != nil {
			return fmt.Errorf("metering: marshal token_snapshot: %w", err)
		}
		snapshot = string(b)
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO call_records
		(request_id, org_id, project_id, api_key_id, user_id, client_request_id, upstream_request_id,
		 endpoint, stream, model, http_status, error_code, error_message, latency_ms, ttft_ms,
		 metered, usage_note, token_snapshot, upstream_error, recorded_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20)`,
		cr.RequestID, cr.OrgID, cr.ProjectID, cr.APIKeyID, nullableEmptyStr(cr.UserID), nullableStr(cr.ClientRequestID),
		nullableStr(cr.UpstreamRequestID), cr.Endpoint, cr.Stream, nullableStr(cr.Model),
		cr.HTTPStatus, nullableStr(cr.ErrorCode), nullableStr(cr.ErrorMessage),
		cr.LatencyMs, nullableInt(cr.TTFTMs), cr.Metered, nullableStr(cr.UsageNote),
		snapshot, upstreamErr, recAt)
	if err != nil {
		return fmt.Errorf("metering: insert call_records: %w", err)
	}
	return nil
}

func insertUsageEvent(ctx context.Context, tx *sql.Tx, ev Event, evTime time.Time) error {
	ue := ev.UsageEvent
	cr := ev.CallRecord
	orgID := ue.OrgID
	if orgID == "" {
		orgID = cr.OrgID
	}
	projectID := ue.ProjectID
	if projectID == "" {
		projectID = cr.ProjectID
	}
	apiKeyID := ue.APIKeyID
	if apiKeyID == "" {
		apiKeyID = cr.APIKeyID
	}
	userID := eventUserID(ev)
	status := ue.Status
	if status == "" {
		status = StatusSuccess
	}
	var upstreamUsage any
	if len(ue.UpstreamUsage) > 0 {
		upstreamUsage = string(ue.UpstreamUsage)
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO usage_events
		(request_id, org_id, project_id, api_key_id, user_id, model_id, model_name,
		 input_tokens, output_tokens, cache_read_tokens, total_tokens,
		 estimated, status, upstream_usage, event_time)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)`,
		ue.RequestID, orgID, projectID, apiKeyID, nullableEmptyStr(userID), ue.ModelID, ue.ModelName,
		ue.InputTokens, ue.OutputTokens, ue.CacheReadTokens, ue.TotalTokens,
		ue.Estimated, status, upstreamUsage, evTime)
	if err != nil {
		return fmt.Errorf("metering: insert usage_events: %w", err)
	}
	return nil
}

// insertUsageCost computes and inserts the usage_costs pt ledger row for a
// usage event (T-PQ-04, ADR-0023, docs/data/metering-model.md §6):
//
//   - the ModelPrice version is matched by the event time against the
//     half-open interval [effective_from, effective_to);
//   - list_cost_micro is computed with the shared ptcalc rounding rule
//     (per-component half-up, integer micro-units);
//   - multiplier_micro is the request-start snapshot carried on the event
//     (UsageEvent.PTMultiplierMicro), so delayed/spooled/replayed events keep
//     the multiplier the gateway reserved with; for events without it (older
//     gateways, synthetic tests) it falls back to the model's current
//     pt_multiplier_micro at write time (models row missing -> 0);
//   - pt_micro = Discount(list_cost_micro, multiplier_micro) (0 for a
//     non-budget model, 0 when no price version matches);
//   - price_version_id is NULL when no price version covers the event time.
//
// It runs inside the same transaction as the usage_events insert, so a failed
// ledger insert rolls the whole event back.
func insertUsageCost(ctx context.Context, tx *sql.Tx, ev Event, evTime time.Time) error {
	ue := ev.UsageEvent
	cr := ev.CallRecord
	orgID := ue.OrgID
	if orgID == "" {
		orgID = cr.OrgID
	}
	projectID := ue.ProjectID
	if projectID == "" {
		projectID = cr.ProjectID
	}
	apiKeyID := ue.APIKeyID
	if apiKeyID == "" {
		apiKeyID = cr.APIKeyID
	}
	userID := eventUserID(ev)

	var dbMultiplier int64
	var hasModel bool
	err := tx.QueryRowContext(ctx, `SELECT pt_multiplier_micro FROM models WHERE id = $1`, ue.ModelID).Scan(&dbMultiplier)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		dbMultiplier = 0
	case err != nil:
		return fmt.Errorf("metering: read model multiplier: %w", err)
	default:
		hasModel = true
	}
	// Request-start multiplier snapshot wins; fall back to the current model
	// multiplier only when the event carries none (docs/data/metering-model.md §6).
	multiplier := dbMultiplier
	if ue.PTMultiplierMicro != nil {
		multiplier = *ue.PTMultiplierMicro
		if multiplier < 0 {
			multiplier = 0
		}
	}

	var priceVersionID sql.NullString
	var listCost, ptMicro int64
	if hasModel {
		var versionID string
		var inputPrice, outputPrice int64
		var cacheRead sql.NullInt64
		err := tx.QueryRowContext(ctx, `SELECT id, input_price, output_price, cache_read_price
			FROM model_prices
			WHERE model_id = $1 AND effective_from <= $2 AND (effective_to IS NULL OR effective_to > $2)
			ORDER BY effective_from DESC LIMIT 1`, ue.ModelID, evTime).
			Scan(&versionID, &inputPrice, &outputPrice, &cacheRead)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			logc.Errorw(ctx, "metering: no price version covers usage event; recording zero pt cost",
				logc.Field("request_id", ue.RequestID), logc.Field("model_id", ue.ModelID),
				logc.Field("event_time", evTime.UTC().Format(time.RFC3339)))
		case err != nil:
			return fmt.Errorf("metering: read model price version: %w", err)
		default:
			priceVersionID = sql.NullString{String: versionID, Valid: true}
			prices := ptcalc.UsagePrices{Input: inputPrice, Output: outputPrice}
			if cacheRead.Valid {
				v := cacheRead.Int64
				prices.CacheRead = &v
			}
			listCost, ptMicro = ptcalc.EventPT(prices, ue.InputTokens, ue.OutputTokens, ue.CacheReadTokens, multiplier)
		}
	} else {
		logc.Errorw(ctx, "metering: model missing for usage event; recording zero pt cost",
			logc.Field("request_id", ue.RequestID), logc.Field("model_id", ue.ModelID),
			logc.Field("event_time", evTime.UTC().Format(time.RFC3339)))
	}

	var priceVersion any
	if priceVersionID.Valid {
		priceVersion = priceVersionID.String
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO usage_costs
		(request_id, event_time, org_id, project_id, api_key_id, user_id, model_id, model_name,
		 list_cost_micro, multiplier_micro, pt_micro, price_version_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
		ON CONFLICT (request_id, event_time) DO NOTHING`,
		ue.RequestID, evTime.UTC(), orgID, projectID, apiKeyID, nullableEmptyStr(userID), ue.ModelID, ue.ModelName,
		listCost, multiplier, ptMicro, priceVersion)
	if err != nil {
		return fmt.Errorf("metering: insert usage_costs: %w", err)
	}
	return nil
}

// eventUserID resolves the owning user of an event: the UsageEvent's UserID
// when present, falling back to the CallRecord's (both are set for Personal
// API Key calls; project key calls have neither, yielding ”).
func eventUserID(ev Event) string {
	if ev.UsageEvent != nil && ev.UsageEvent.UserID != "" {
		return ev.UsageEvent.UserID
	}
	return ev.CallRecord.UserID
}

// incrementAggregates upserts the hour and day UTC buckets for one usage
// event (pure additive; docs/data/metering-model.md §4.3, §5). userID is the
// owning user (” for Project API Key calls).
func incrementAggregates(ctx context.Context, tx *sql.Tx, ue *UsageEvent, evTime time.Time, userID string) error {
	evTime = evTime.UTC()
	hour := time.Date(evTime.Year(), evTime.Month(), evTime.Day(), evTime.Hour(), 0, 0, 0, time.UTC)
	day := time.Date(evTime.Year(), evTime.Month(), evTime.Day(), 0, 0, 0, 0, time.UTC)
	interrupted := 0
	if ue.Status == StatusInterrupted {
		interrupted = 1
	}
	estimated := 0
	if ue.Estimated {
		estimated = 1
	}
	for _, b := range []struct {
		granularity string
		start       time.Time
	}{{"hour", hour}, {"day", day}} {
		_, err := tx.ExecContext(ctx, `INSERT INTO usage_aggregates
			(granularity, bucket_start, org_id, project_id, api_key_id, model_id, user_id,
			 requests, input_tokens, output_tokens, cache_read_tokens, total_tokens,
			 interrupted_requests, estimated_events, updated_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,1,$8,$9,$10,$11,$12,$13,now())
			ON CONFLICT (granularity, bucket_start, project_id, api_key_id, model_id, user_id)
			DO UPDATE SET
				requests = usage_aggregates.requests + 1,
				input_tokens = usage_aggregates.input_tokens + EXCLUDED.input_tokens,
				output_tokens = usage_aggregates.output_tokens + EXCLUDED.output_tokens,
				cache_read_tokens = usage_aggregates.cache_read_tokens + EXCLUDED.cache_read_tokens,
				total_tokens = usage_aggregates.total_tokens + EXCLUDED.total_tokens,
				interrupted_requests = usage_aggregates.interrupted_requests + EXCLUDED.interrupted_requests,
				estimated_events = usage_aggregates.estimated_events + EXCLUDED.estimated_events,
				updated_at = now()`,
			b.granularity, b.start, ue.OrgID, ue.ProjectID, ue.APIKeyID, ue.ModelID, userID,
			ue.InputTokens, ue.OutputTokens, ue.CacheReadTokens, ue.TotalTokens,
			interrupted, estimated)
		if err != nil {
			return fmt.Errorf("metering: upsert usage_aggregates (%s): %w", b.granularity, err)
		}
	}
	return nil
}

// callRecordDiffers reports whether the stored call record under request_id
// differs from the incoming payload (keeping the first payload and alerting,
// docs/data/metering-model.md §5).
func callRecordDiffers(ctx context.Context, tx *sql.Tx, cr CallRecord) (bool, error) {
	var httpStatus int
	var metered bool
	var endpoint string
	err := tx.QueryRowContext(ctx,
		`SELECT http_status, metered, endpoint FROM call_records WHERE request_id = $1 LIMIT 1`,
		cr.RequestID).Scan(&httpStatus, &metered, &endpoint)
	if errors.Is(err, sql.ErrNoRows) {
		// Registry claimed but the detail row is missing: still a mismatch
		// worth alerting; do not insert a second detail row.
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("metering: read stored call_record: %w", err)
	}
	return httpStatus != cr.HTTPStatus || metered != cr.Metered || endpoint != cr.Endpoint, nil
}

// usageEventDiffers reports whether the stored usage event under request_id
// differs from the incoming payload.
func usageEventDiffers(ctx context.Context, tx *sql.Tx, ue UsageEvent) (bool, error) {
	var total, input, output int64
	var status string
	err := tx.QueryRowContext(ctx,
		`SELECT total_tokens, input_tokens, output_tokens, status FROM usage_events WHERE request_id = $1 LIMIT 1`,
		ue.RequestID).Scan(&total, &input, &output, &status)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("metering: read stored usage_event: %w", err)
	}
	wantStatus := ue.Status
	if wantStatus == "" {
		wantStatus = StatusSuccess
	}
	return total != ue.TotalTokens || input != ue.InputTokens || output != ue.OutputTokens || status != wantStatus, nil
}

func nullableStr(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}

// nullableEmptyStr maps an empty attribution string (project key calls have
// no owning user) to SQL NULL.
func nullableEmptyStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullableInt(n *int) any {
	if n == nil {
		return nil
	}
	return *n
}
