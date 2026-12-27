// Package rebuild implements the daily usage_aggregates day-bucket rebuild
// (docs/data/metering-model.md §5, T-MT-06):
//
//   - Day recomputes one UTC day's `day` granularity buckets from
//     usage_events and replaces them inside a single transaction (delete the
//     day's day-buckets, then insert the recomputed rows);
//   - BeforeAndEarlier rebuilds yesterday and every day in the lookback
//     window (default 7), never today (today is still being aggregated
//     incrementally).
//
// Hour buckets are left untouched (they are rolled up daily by the rebuild
// only for the day granularity; hour buckets are reconciled by their own
// incremental writes).
package rebuild

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// DayReport summarises one Day rebuild.
type DayReport struct {
	// Day is the UTC day rebuilt (midnight).
	Day time.Time
	// Rows is the number of day-bucket rows written.
	Rows int64
}

// Report summarises one BeforeAndEarlier run.
type Report struct {
	Now  time.Time
	Days []time.Time
	Rows int64
}

// Day recomputes the day-granularity usage_aggregates rows for the UTC day
// containing day (00:00 UTC) from usage_events and replaces them atomically.
func Day(ctx context.Context, db *sql.DB, day time.Time) (DayReport, error) {
	if db == nil {
		return DayReport{}, fmt.Errorf("rebuild: nil database")
	}
	d := day.UTC()
	start := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 0, 1)

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return DayReport{}, fmt.Errorf("rebuild: begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Recompute from the append-only source of truth for all buckets that
	// fall inside the day; only day-granularity rows are replaced. The
	// user_id dimension groups personal calls per user and project key calls
	// under '' — the same dimension set as the incremental upsert.
	rows, err := tx.QueryContext(ctx, `
		SELECT org_id, project_id, api_key_id, model_id, COALESCE(user_id, ''),
		       count(*)::bigint,
		       COALESCE(sum(input_tokens), 0)::bigint,
		       COALESCE(sum(output_tokens), 0)::bigint,
		       COALESCE(sum(cache_read_tokens), 0)::bigint,
		       COALESCE(sum(total_tokens), 0)::bigint,
		       COALESCE(sum(CASE WHEN status = 'interrupted' THEN 1 ELSE 0 END), 0)::bigint,
		       COALESCE(sum(CASE WHEN estimated THEN 1 ELSE 0 END), 0)::bigint
		FROM usage_events
		WHERE event_time >= $1 AND event_time < $2
		GROUP BY org_id, project_id, api_key_id, model_id, COALESCE(user_id, '')`, start, end)
	if err != nil {
		return DayReport{}, fmt.Errorf("rebuild: aggregate usage_events for %s: %w", start.Format("2006-01-02"), err)
	}
	type row struct {
		orgID, projectID, apiKeyID, modelID, userID                   string
		requests, input, output, cache, total, interrupted, estimated int64
	}
	var buf []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.orgID, &r.projectID, &r.apiKeyID, &r.modelID, &r.userID,
			&r.requests, &r.input, &r.output, &r.cache, &r.total, &r.interrupted, &r.estimated); err != nil {
			rows.Close()
			return DayReport{}, fmt.Errorf("rebuild: scan: %w", err)
		}
		buf = append(buf, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return DayReport{}, fmt.Errorf("rebuild: iterate: %w", err)
	}
	rows.Close()

	// Replace this day's day-granularity buckets (transactional delete +
	// insert). Rows for other days and hour granularity are untouched.
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM usage_aggregates WHERE granularity = 'day' AND bucket_start = $1`, start); err != nil {
		return DayReport{}, fmt.Errorf("rebuild: delete day buckets: %w", err)
	}
	for _, r := range buf {
		if _, err := tx.ExecContext(ctx, `INSERT INTO usage_aggregates
			(granularity, bucket_start, org_id, project_id, api_key_id, model_id, user_id,
			 requests, input_tokens, output_tokens, cache_read_tokens, total_tokens,
			 interrupted_requests, estimated_events, updated_at)
			VALUES ('day', $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, now())
			ON CONFLICT (granularity, bucket_start, project_id, api_key_id, model_id, user_id)
			DO UPDATE SET
				org_id = EXCLUDED.org_id,
				requests = EXCLUDED.requests,
				input_tokens = EXCLUDED.input_tokens,
				output_tokens = EXCLUDED.output_tokens,
				cache_read_tokens = EXCLUDED.cache_read_tokens,
				total_tokens = EXCLUDED.total_tokens,
				interrupted_requests = EXCLUDED.interrupted_requests,
				estimated_events = EXCLUDED.estimated_events,
				updated_at = now()`,
			start, r.orgID, r.projectID, r.apiKeyID, r.modelID, r.userID,
			r.requests, r.input, r.output, r.cache, r.total, r.interrupted, r.estimated); err != nil {
			return DayReport{}, fmt.Errorf("rebuild: insert day bucket: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return DayReport{}, fmt.Errorf("rebuild: commit: %w", err)
	}
	return DayReport{Day: start, Rows: int64(len(buf))}, nil
}

// BeforeAndEarlier rebuilds yesterday and the earlier `days` UTC days
// (clamped to at least 1 = yesterday only). Today's bucket is never rebuilt.
// The caller (the scheduled job) is responsible for single-instance locking.
func BeforeAndEarlier(ctx context.Context, db *sql.DB, now time.Time, days int) (Report, error) {
	now = now.UTC()
	rep := Report{Now: now}
	if days < 1 {
		days = 1
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	for i := 1; i <= days; i++ {
		d := today.AddDate(0, 0, -i)
		dr, err := Day(ctx, db, d)
		if err != nil {
			return rep, err
		}
		rep.Days = append(rep.Days, d)
		rep.Rows += dr.Rows
	}
	return rep, nil
}
