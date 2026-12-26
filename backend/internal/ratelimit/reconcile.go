package ratelimit

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/zeromicro/go-zero/core/logc"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// ReconcileOptions configures one monthly-quota reconciliation run
// (docs/data/quota-and-rate-limit.md §6; T-QL-09). The usage service (IMP-12)
// calls ReconcileMonthlyQuota from its daily task.
type ReconcileOptions struct {
	// Clock is the time source deciding the UTC month (testing-strategy.md
	// §2.3). nil means clock.System{}.
	Clock clock.Clock
	// Now overrides the month timestamp when Clock is nil (convenience for
	// callers that already have a timestamp); zero means time.Now().
	Now time.Time
	// ProjectIDs restricts the run to these projects (nil/empty = every
	// project present in usage_events or with a Redis counter for the month).
	ProjectIDs []string
	// Observer receives an EventReconcileDiff event for every corrected
	// project (alerting hook; optional).
	Observer Observer
}

// ProjectReconcile is the per-project outcome of a reconciliation run.
type ProjectReconcile struct {
	ProjectID         string
	UsageEventsTokens int64
	RedisBefore       int64
	// Diff is RedisBefore - UsageEventsTokens (positive = Redis over-counted,
	// negative = Redis under-counted).
	Diff int64
	// Ratio is the absolute difference as a fraction of usage_events tokens:
	// |Diff| / max(UsageEventsTokens, 1). The daily reconciliation alert
	// compares this ratio against 0.001 (0.1%, observability.md §4).
	Ratio float64
	Fixed bool
}

// ReconcileReport is the outcome of one reconciliation run.
type ReconcileReport struct {
	// Month is the reconciled UTC month as yyyymm.
	Month           string
	ProjectsChecked int
	FixedCount      int
	DiffCount       int
	Projects        []ProjectReconcile
	// Differences holds only the projects whose Redis counter differed from
	// usage_events (the alerting list; > 0.1% diff is an alert per
	// docs/operations/observability.md §4).
	Differences []ProjectReconcile
}

// ReconcileMonthlyQuota recomputes each project's monthly token usage for the
// UTC calendar month of opts.Clock/opts.Now from usage_events.total_tokens
// (including estimated events; usage_events is the source of truth, ADR-0008)
// and corrects the Redis counter quota:month:<project_id>:<yyyymm> when it
// differs, restoring the end-of-month+7d TTL. It returns the report; observers/logs carry
// the difference signal. observers/logs carry the difference signal.
//
// db and rds must be non-nil for a reconciliation; missing Redis counters are
// treated as 0.
func ReconcileMonthlyQuota(ctx context.Context, db *sql.DB, rds *redis.Redis, opts ReconcileOptions) (*ReconcileReport, error) {
	if db == nil {
		return nil, errors.New("ratelimit: reconcile requires a database")
	}
	if rds == nil {
		return nil, errors.New("ratelimit: reconcile requires redis")
	}
	now := reconcileNow(opts)
	monthKey := now.UTC().Format("200601")
	start, end := MonthBounds(now)
	expiry := QuotaMonthExpiry(now)
	obs := opts.Observer
	if obs == nil {
		obs = NoopObserver{}
	}

	usage, err := sumUsageEvents(ctx, db, start, end, opts.ProjectIDs)
	if err != nil {
		return nil, err
	}
	redisCounts, err := scanMonthlyCounters(ctx, rds, now, monthKey, opts.ProjectIDs)
	if err != nil {
		return nil, err
	}

	ids := map[string]struct{}{}
	for id := range usage {
		ids[id] = struct{}{}
	}
	for id := range redisCounts {
		ids[id] = struct{}{}
	}
	ordered := make([]string, 0, len(ids))
	for id := range ids {
		ordered = append(ordered, id)
	}
	sort.Strings(ordered)

	report := &ReconcileReport{Month: monthKey}
	for _, pid := range ordered {
		want := usage[pid]
		before := redisCounts[pid]
		entry := ProjectReconcile{
			ProjectID:         pid,
			UsageEventsTokens: want,
			RedisBefore:       before,
			Diff:              before - want,
		}
		entry.Ratio = ReconcileRatio(entry.Diff, want)
		report.ProjectsChecked++
		if entry.Diff != 0 {
			report.DiffCount++
			if err := setMonthlyCounter(ctx, rds, MonthlyQuotaKey(pid, now), want, expiry); err != nil {
				return report, fmt.Errorf("ratelimit: fix monthly counter for %s: %w", pid, err)
			}
			entry.Fixed = true
			report.FixedCount++
			report.Differences = append(report.Differences, entry)
			obs.Observe(Event{Kind: EventReconcileDiff, ProjectID: pid, Diff: entry.Diff, Ratio: entry.Ratio})
			logc.Errorw(ctx, "monthly quota reconciliation difference",
				logc.Field("project_id", pid),
				logc.Field("month", monthKey),
				logc.Field("redis", before),
				logc.Field("usage_events", want),
				logc.Field("diff", entry.Diff))
		}
		report.Projects = append(report.Projects, entry)
	}
	return report, nil
}

// ReconcileRatio is the alerting unit of the daily reconciliation: the
// absolute token difference over the authoritative usage_events total
// (|diff| / max(usageEventsTokens, 1)); both over- and under-counts alert.
func ReconcileRatio(diff, usageEventsTokens int64) float64 {
	if diff < 0 {
		diff = -diff
	}
	if usageEventsTokens < 1 {
		usageEventsTokens = 1
	}
	return float64(diff) / float64(usageEventsTokens)
}

func reconcileNow(opts ReconcileOptions) time.Time {
	if opts.Clock != nil {
		return opts.Clock.Now().UTC()
	}
	if !opts.Now.IsZero() {
		return opts.Now.UTC()
	}
	return time.Now().UTC()
}

// sumUsageEvents aggregates usage_events.total_tokens per project for the
// half-open [start, end) UTC month.
func sumUsageEvents(ctx context.Context, db *sql.DB, start, end time.Time, projectIDs []string) (map[string]int64, error) {
	const base = `SELECT project_id, COALESCE(SUM(total_tokens), 0)::bigint FROM usage_events
		WHERE event_time >= $1 AND event_time < $2`
	query := base + ` GROUP BY project_id`
	args := []any{start, end}
	if len(projectIDs) > 0 {
		query = base + ` AND project_id = ANY($3) GROUP BY project_id`
		args = append(args, projectIDs)
	}
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("ratelimit: sum usage_events: %w", err)
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var pid string
		var total int64
		if err := rows.Scan(&pid, &total); err != nil {
			return nil, fmt.Errorf("ratelimit: scan usage_events sum: %w", err)
		}
		out[pid] = total
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("ratelimit: iterate usage_events sum: %w", err)
	}
	return out, nil
}

// scanMonthlyCounters finds the projects that have a Redis quota:month counter
// for the given yyyymm.
func scanMonthlyCounters(ctx context.Context, rds *redis.Redis, now time.Time, monthKey string, projectIDs []string) (map[string]int64, error) {
	out := map[string]int64{}
	pattern := "quota:month:*:" + monthKey
	suffix := ":" + monthKey
	var cursor uint64
	for {
		keys, next, err := rds.ScanCtx(ctx, cursor, pattern, 500)
		if err != nil {
			return nil, fmt.Errorf("ratelimit: scan monthly quota keys: %w", err)
		}
		for _, k := range keys {
			rest := strings.TrimPrefix(k, "quota:month:")
			pid := strings.TrimSuffix(rest, suffix)
			if pid == "" || pid == rest {
				continue
			}
			out[pid] = 0
		}
		if next == 0 {
			break
		}
		cursor = next
	}
	if len(projectIDs) > 0 {
		want := map[string]struct{}{}
		for _, id := range projectIDs {
			want[id] = struct{}{}
		}
		for pid := range out {
			if _, ok := want[pid]; !ok {
				delete(out, pid)
			}
		}
	}
	for pid := range out {
		v, err := rds.GetCtx(ctx, MonthlyQuotaKey(pid, now))
		if err != nil {
			return nil, fmt.Errorf("ratelimit: read monthly counter for %s: %w", pid, err)
		}
		if v == "" {
			continue
		}
		n, ok := toInt64(v)
		if !ok {
			n = 0
		}
		out[pid] = n
	}
	return out, nil
}

// setMonthlyCounter writes the authoritative value with the end-of-month+7d
// expiry (PXAT). The key is created if missing.
func setMonthlyCounter(ctx context.Context, rds *redis.Redis, key string, value int64, expiry time.Time) error {
	if _, err := rds.DoCtx(ctx, "SET", key, value); err != nil {
		return err
	}
	_, err := rds.DoCtx(ctx, "PEXPIREAT", key, expiry.UnixMilli())
	return err
}
