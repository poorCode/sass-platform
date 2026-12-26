// Package usage implements the console usage query, summary and async CSV
// export use cases (docs/api/console-api.md §2.6, §4, §6;
// docs/data/metering-model.md §8):
//
//   - GET /usage reads the hourly/daily usage_aggregates buckets grouped by
//     project, key or model over an RFC 3339 UTC range of at most 366 days,
//     buckets ascending by bucket_start;
//   - GET /usage/summary returns the KPI (requests, total tokens, error rate,
//     average latency) and the requests/tokens/error-rate series for the
//     range from call_records;
//   - POST /usage/exports creates an asynchronous UsageEvent-level CSV export
//     (row cap ~1M; idempotency handled at the handler layer) and
//     GET /usage/exports/:id reports its status and download link; the
//     authenticated download endpoint streams the CSV file once complete.
//
// All queries are tenant-scoped (ADR-0001); cross-org export ids are 404
// not_found (T-ISO-01).
package usage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/access"
	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/timeparams"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
	"github.com/poorCode/sass-platform/backend/internal/tenant"
)

// Granularities and dimensions accepted by GET /usage.
const (
	GranularityHour = "hour"
	GranularityDay  = "day"

	DimensionProject = "project"
	DimensionKey     = "key"
	DimensionModel   = "model"

	// MaxRangeDays caps the /usage, /usage/summary and export time ranges
	// (docs/api/console-api.md §4).
	MaxRangeDays = 366

	// DefaultRange is the default /usage range when from/to are omitted.
	DefaultRange = 7 * 24 * time.Hour
	// DefaultGranularity and DefaultDimension are the /usage defaults.
	DefaultGranularity = GranularityDay
	DefaultDimension   = DimensionProject
	// DefaultSummaryRange is the /usage/summary default.
	DefaultSummaryRange = "24h"

	// DefaultExportMaxRows is the ~1M row cap for CSV exports.
	DefaultExportMaxRows int64 = 1_000_000
	// ExportTTL is how long a completed export remains downloadable.
	ExportTTL = 7 * 24 * time.Hour
	// ExportStaleAfter is how long a job may stay in `running` before a
	// restarted replica treats the worker as crashed and marks it failed
	// (RecoverPending).
	ExportStaleAfter = 30 * time.Minute
)

// Bucket is one aggregated usage bucket (GET /usage).
type Bucket struct {
	BucketStart         time.Time
	DimensionValue      string
	ProjectID           string
	APIKeyID            string
	ModelID             string
	Requests            int64
	InputTokens         int64
	OutputTokens        int64
	CacheReadTokens     int64
	TotalTokens         int64
	InterruptedRequests int64
	EstimatedEvents     int64
}

// QueryInput is the input of QueryUsage.
type QueryInput struct {
	Granularity string
	Dimension   string
	Project     string
	Key         string
	Model       string
	From        string
	To          string
}

// QueryResult is the GET /usage response.
type QueryResult struct {
	Granularity string
	Dimension   string
	Buckets     []Bucket
}

// SeriesPoint is one point of the /usage/summary series.
type SeriesPoint struct {
	BucketStart time.Time
	Requests    int64
	TotalTokens int64
	ErrorRate   float64
}

// Summary is the GET /usage/summary response.
type Summary struct {
	Requests     int64
	TotalTokens  int64
	ErrorRate    float64
	AvgLatencyMs int64
	Series       []SeriesPoint
}

// Config configures the usage Service.
type Config struct {
	// ExportMaxRows is the per-export row cap (~1M). Export bytes are stored
	// in PostgreSQL (usage_exports.file_data) so any replica can serve the
	// download (deployment.md §2.1 stateless services).
	ExportMaxRows int64
}

// Service implements the usage use cases.
type Service struct {
	db  *sql.DB
	clk clock.Clock
	cfg Config

	workerOnce sync.Once
	workerCh   chan string
}

// NewService creates the usage Service.
func NewService(db *sql.DB, clk clock.Clock, cfg Config) *Service {
	if clk == nil {
		clk = clock.System{}
	}
	if cfg.ExportMaxRows <= 0 {
		cfg.ExportMaxRows = DefaultExportMaxRows
	}
	return &Service{db: db, clk: clk, cfg: cfg}
}

func parseGranularity(v string) (string, error) {
	if v == "" {
		return DefaultGranularity, nil
	}
	if v != GranularityHour && v != GranularityDay {
		return "", apperror.ValidationFailed("granularity", "granularity must be hour or day")
	}
	return v, nil
}

func parseDimension(v string) (string, error) {
	if v == "" {
		return DefaultDimension, nil
	}
	if v != DimensionProject && v != DimensionKey && v != DimensionModel {
		return "", apperror.ValidationFailed("dimension", "dimension must be project, key or model")
	}
	return v, nil
}

// resolveModel maps a model filter value (internal id mdl_... or public
// model_name) to the internal model id stored in usage_aggregates. It returns
// the raw value when no catalog row matches.
func resolveModel(ctx context.Context, db *sql.DB, value string) (string, error) {
	if value == "" {
		return "", nil
	}
	var id string
	err := db.QueryRowContext(ctx, `SELECT id FROM models WHERE id = $1 OR model_name = $1 LIMIT 1`, value).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return value, nil
	}
	if err != nil {
		return "", fmt.Errorf("usage: resolve model filter: %w", err)
	}
	return id, nil
}

// QueryUsage returns usage_aggregates buckets for the session's org grouped by
// dimension (project, key or model), ascending by bucket_start.
func (s *Service) QueryUsage(ctx context.Context, sess *auth.Session, in QueryInput) (*QueryResult, error) {
	if _, _, err := access.RequirePermission(ctx, s.db, sess, rbac.Read); err != nil {
		return nil, err
	}
	scope, err := access.ScopeFor(sess)
	if err != nil {
		return nil, err
	}
	gran, err := parseGranularity(in.Granularity)
	if err != nil {
		return nil, err
	}
	dim, err := parseDimension(in.Dimension)
	if err != nil {
		return nil, err
	}
	now := s.clk.Now().UTC()
	from, err := timeparams.ParseOptional("from", in.From, now.Add(-DefaultRange))
	if err != nil {
		return nil, err
	}
	to, err := timeparams.ParseOptional("to", in.To, now)
	if err != nil {
		return nil, err
	}
	if err := timeparams.ValidateRange(from, to, MaxRangeDays); err != nil {
		return nil, err
	}
	modelID, err := resolveModel(ctx, s.db, in.Model)
	if err != nil {
		return nil, err
	}

	scoped := tenant.NewScoped(s.db, scope)
	const sumCols = `coalesce(sum(requests), 0), coalesce(sum(input_tokens), 0), coalesce(sum(output_tokens), 0),
		coalesce(sum(cache_read_tokens), 0), coalesce(sum(total_tokens), 0),
		coalesce(sum(interrupted_requests), 0), coalesce(sum(estimated_events), 0)`
	const where = `WHERE ua.org_id = $1 AND ua.granularity = $2 AND ua.bucket_start >= $3 AND ua.bucket_start < $4
		AND ($5 = '' OR ua.project_id = $5) AND ($6 = '' OR ua.api_key_id = $6) AND ($7 = '' OR ua.model_id = $7)`
	var query string
	switch dim {
	case DimensionProject:
		query = `SELECT ua.bucket_start, ua.project_id, ua.project_id, ''::text, ''::text, ` + sumCols + `
			FROM usage_aggregates ua ` + where + `
			GROUP BY ua.bucket_start, ua.project_id ORDER BY ua.bucket_start ASC, ua.project_id ASC`
	case DimensionKey:
		query = `SELECT ua.bucket_start, ua.api_key_id, min(ua.project_id), ua.api_key_id, ''::text, ` + sumCols + `
			FROM usage_aggregates ua ` + where + `
			GROUP BY ua.bucket_start, ua.api_key_id ORDER BY ua.bucket_start ASC, ua.api_key_id ASC`
	default: // DimensionModel
		// dimension_value carries the public model_name (falling back to the
		// internal id when the catalog row is gone) so the console can render a
		// model ranking without a second id->name lookup.
		query = `SELECT ua.bucket_start, coalesce(m.model_name, ua.model_id), ''::text, ''::text, ua.model_id, ` + sumCols + `
			FROM usage_aggregates ua
			LEFT JOIN models m ON m.id = ua.model_id ` + where + `
			GROUP BY ua.bucket_start, ua.model_id, m.model_name
			ORDER BY ua.bucket_start ASC, coalesce(m.model_name, ua.model_id) ASC`
	}
	rows, err := scoped.Query(ctx, query, gran, from, to, in.Project, in.Key, modelID)
	if err != nil {
		return nil, fmt.Errorf("usage: query buckets: %w", err)
	}
	defer rows.Close()
	buckets := make([]Bucket, 0)
	for rows.Next() {
		var b Bucket
		if err := rows.Scan(&b.BucketStart, &b.DimensionValue, &b.ProjectID, &b.APIKeyID, &b.ModelID,
			&b.Requests, &b.InputTokens, &b.OutputTokens, &b.CacheReadTokens, &b.TotalTokens,
			&b.InterruptedRequests, &b.EstimatedEvents); err != nil {
			return nil, fmt.Errorf("usage: scan bucket: %w", err)
		}
		b.BucketStart = b.BucketStart.UTC()
		buckets = append(buckets, b)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("usage: buckets rows: %w", err)
	}
	return &QueryResult{Granularity: gran, Dimension: dim, Buckets: buckets}, nil
}

// summaryRanges maps the ?range= value to its duration and series bucket unit.
var summaryRanges = map[string]struct {
	dur  time.Duration
	unit string
}{
	"24h": {24 * time.Hour, "hour"},
	"7d":  {7 * 24 * time.Hour, "hour"},
	"30d": {30 * 24 * time.Hour, "day"},
	"90d": {90 * 24 * time.Hour, "day"},
}

// SummaryRange returns the supported ?range= values (for documentation/tests).
func SummaryRange() []string { return []string{"24h", "7d", "30d", "90d"} }

// GetSummary returns the overview KPIs and series for the session's org over
// the requested range (24h | 7d | 30d | 90d; default 24h).
func (s *Service) GetSummary(ctx context.Context, sess *auth.Session, rng string) (*Summary, error) {
	if _, _, err := access.RequirePermission(ctx, s.db, sess, rbac.Read); err != nil {
		return nil, err
	}
	scope, err := access.ScopeFor(sess)
	if err != nil {
		return nil, err
	}
	if rng == "" {
		rng = DefaultSummaryRange
	}
	spec, ok := summaryRanges[rng]
	if !ok {
		return nil, apperror.ValidationFailed("range", "range must be one of 24h, 7d, 30d, 90d")
	}
	now := s.clk.Now().UTC()
	from := now.Add(-spec.dur)
	scoped := tenant.NewScoped(s.db, scope)

	const tokenSum = `coalesce(sum(coalesce((token_snapshot->>'total_tokens')::bigint, 0)), 0)`
	const isErr = `(http_status >= 400 OR error_code IS NOT NULL)`

	var total, errs int64
	var avgLatency int64
	var totalTokens int64
	if err := scoped.QueryRow(ctx, `
		SELECT count(*), count(*) FILTER (WHERE `+isErr+`), coalesce(avg(latency_ms), 0)::bigint, `+tokenSum+`
		FROM call_records
		WHERE org_id = $1 AND recorded_at >= $2 AND recorded_at < $3`, from, now).
		Scan(&total, &errs, &avgLatency, &totalTokens); err != nil {
		return nil, fmt.Errorf("usage: summary totals: %w", err)
	}
	rows, err := scoped.Query(ctx, `
		SELECT date_trunc($4, recorded_at AT TIME ZONE 'UTC') AT TIME ZONE 'UTC' AS bucket,
		       count(*) AS requests,
		       `+tokenSum+` AS tokens,
		       count(*) FILTER (WHERE `+isErr+`) AS errors
		FROM call_records
		WHERE org_id = $1 AND recorded_at >= $2 AND recorded_at < $3
		GROUP BY bucket ORDER BY bucket ASC`, from, now, spec.unit)
	if err != nil {
		return nil, fmt.Errorf("usage: summary series: %w", err)
	}
	defer rows.Close()
	series := make([]SeriesPoint, 0)
	for rows.Next() {
		var p SeriesPoint
		var errors int64
		if err := rows.Scan(&p.BucketStart, &p.Requests, &p.TotalTokens, &errors); err != nil {
			return nil, fmt.Errorf("usage: scan series: %w", err)
		}
		p.BucketStart = p.BucketStart.UTC()
		if p.Requests > 0 {
			p.ErrorRate = float64(errors) / float64(p.Requests)
		}
		series = append(series, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("usage: series rows: %w", err)
	}
	rate := 0.0
	if total > 0 {
		rate = float64(errs) / float64(total)
	}
	return &Summary{Requests: total, TotalTokens: totalTokens, ErrorRate: rate, AvgLatencyMs: avgLatency, Series: series}, nil
}
