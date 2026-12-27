package metering

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Aggregate granularities (docs/data/metering-model.md §4.3).
const (
	GranularityHour = "hour"
	GranularityDay  = "day"
)

// AggregateQuery selects usage_aggregates buckets
// (docs/data/metering-model.md §8: the control-plane usage queries read
// usage_aggregates; recent 7/30-day curves read hour buckets, long ranges
// read day buckets; org-level aggregates across projects via org_id).
type AggregateQuery struct {
	// Granularity is "hour" or "day".
	Granularity string
	// OrgID is required for tenant isolation.
	OrgID string
	// Optional dimension filters.
	ProjectID string
	APIKeyID  string
	ModelID   string
	// UserID filters to one owning user (personal calls); empty means no
	// user filter (all rows, including project key rows with user_id = '').
	UserID string
	// From is inclusive; To is exclusive (half-open [From, To)).
	From time.Time
	To   time.Time
}

// AggregateRow is one usage_aggregates bucket row.
type AggregateRow struct {
	Granularity         string
	BucketStart         time.Time
	OrgID               string
	ProjectID           string
	APIKeyID            string
	ModelID             string
	UserID              string
	Requests            int64
	InputTokens         int64
	OutputTokens        int64
	CacheReadTokens     int64
	TotalTokens         int64
	InterruptedRequests int64
	EstimatedEvents     int64
}

// QueryAggregates reads usage_aggregates for q, ordered by bucket_start,
// project_id, api_key_id, model_id, user_id. It is the documented usage query
// semantics: aggregates only (never scans the append-only detail tables).
func QueryAggregates(ctx context.Context, db *sql.DB, q AggregateQuery) ([]AggregateRow, error) {
	if db == nil {
		return nil, errors.New("metering: nil database")
	}
	if q.Granularity != GranularityHour && q.Granularity != GranularityDay {
		return nil, fmt.Errorf("metering: invalid granularity %q (want hour or day)", q.Granularity)
	}
	if q.OrgID == "" {
		return nil, errors.New("metering: QueryAggregates requires org_id")
	}
	var sb strings.Builder
	sb.WriteString(`SELECT granularity, bucket_start, org_id, project_id, api_key_id, model_id, user_id,
		requests, input_tokens, output_tokens, cache_read_tokens, total_tokens,
		interrupted_requests, estimated_events
		FROM usage_aggregates WHERE granularity = $1 AND org_id = $2`)
	args := []any{q.Granularity, q.OrgID}
	if !q.From.IsZero() {
		args = append(args, q.From.UTC())
		sb.WriteString(fmt.Sprintf(" AND bucket_start >= $%d", len(args)))
	}
	if !q.To.IsZero() {
		args = append(args, q.To.UTC())
		sb.WriteString(fmt.Sprintf(" AND bucket_start < $%d", len(args)))
	}
	if q.ProjectID != "" {
		args = append(args, q.ProjectID)
		sb.WriteString(fmt.Sprintf(" AND project_id = $%d", len(args)))
	}
	if q.APIKeyID != "" {
		args = append(args, q.APIKeyID)
		sb.WriteString(fmt.Sprintf(" AND api_key_id = $%d", len(args)))
	}
	if q.ModelID != "" {
		args = append(args, q.ModelID)
		sb.WriteString(fmt.Sprintf(" AND model_id = $%d", len(args)))
	}
	if q.UserID != "" {
		args = append(args, q.UserID)
		sb.WriteString(fmt.Sprintf(" AND user_id = $%d", len(args)))
	}
	sb.WriteString(` ORDER BY bucket_start, project_id, api_key_id, model_id, user_id`)

	rows, err := db.QueryContext(ctx, sb.String(), args...)
	if err != nil {
		return nil, fmt.Errorf("metering: query usage_aggregates: %w", err)
	}
	defer rows.Close()
	var out []AggregateRow
	for rows.Next() {
		var r AggregateRow
		if err := rows.Scan(&r.Granularity, &r.BucketStart, &r.OrgID, &r.ProjectID, &r.APIKeyID, &r.ModelID, &r.UserID,
			&r.Requests, &r.InputTokens, &r.OutputTokens, &r.CacheReadTokens, &r.TotalTokens,
			&r.InterruptedRequests, &r.EstimatedEvents); err != nil {
			return nil, fmt.Errorf("metering: scan usage_aggregates: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
