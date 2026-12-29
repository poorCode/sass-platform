package ratelimit

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/apikey"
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

// PersonalMember identifies one (org_id, user_id) member for the personal
// quota reconciliation filter.
type PersonalMember struct {
	OrgID  string
	UserID string
}

// ReconcilePersonalOptions configures one personal-quota reconciliation run
// (docs/data/quota-and-rate-limit.md §6; T-PQ-05).
type ReconcilePersonalOptions struct {
	// Clock decides the UTC month (nil = clock.System{}).
	Clock clock.Clock
	// Now overrides the month timestamp when Clock is nil; zero = time.Now().
	Now time.Time
	// Members restricts the run to these members (nil/empty = every member
	// present in usage_costs or with a personal counter key for the month).
	Members []PersonalMember
	// Observer receives an EventReconcileDiff event (OrgID/UserID set) for
	// every corrected member.
	Observer Observer
}

// PersonalReconcile is the per-member outcome of a personal-quota
// reconciliation run.
type PersonalReconcile struct {
	OrgID  string
	UserID string
	// UsageCostsPTMicro is the authoritative monthly pt total from the
	// usage_costs ledger (SUM(pt_micro) for the member's events in the month).
	UsageCostsPTMicro int64
	RedisBefore       int64
	// Diff is RedisBefore - UsageCostsPTMicro (positive = Redis over-counted).
	Diff int64
	// Ratio is |Diff| / max(UsageCostsPTMicro, 1) (the alerting unit,
	// > 0.001 = 0.1%).
	Ratio float64
	Fixed bool
}

// PersonalReconcileReport is the outcome of one personal reconciliation run.
type PersonalReconcileReport struct {
	// Month is the reconciled UTC month as yyyymm.
	Month          string
	MembersChecked int
	FixedCount     int
	DiffCount      int
	Members        []PersonalReconcile
	Differences    []PersonalReconcile
}

// ReconcilePersonalQuota recomputes each member's monthly personal pt usage
// for the UTC calendar month of opts.Clock/opts.Now from the pt ledger
// usage_costs.pt_micro (user_id IS NOT NULL; the ledger is written in the
// same transaction as usage_events, docs/data/metering-model.md §4.4, §6) and
// corrects the Redis counter quota:personal:<org_id>:<user_id>:<yyyymm>
// (end-of-month + 7d TTL) when it differs. Every correction emits an
// EventReconcileDiff event with OrgID/UserID and logs the difference.
//
// db and rds must be non-nil; a missing Redis counter counts as 0.
func ReconcilePersonalQuota(ctx context.Context, db *sql.DB, rds *redis.Redis, opts ReconcilePersonalOptions) (*PersonalReconcileReport, error) {
	if db == nil {
		return nil, errors.New("ratelimit: reconcile requires a database")
	}
	if rds == nil {
		return nil, errors.New("ratelimit: reconcile requires redis")
	}
	now := reconcileNow(ReconcileOptions{Clock: opts.Clock, Now: opts.Now})
	monthKey := now.UTC().Format("200601")
	start, end := MonthBounds(now)
	expiry := QuotaMonthExpiry(now)
	obs := opts.Observer
	if obs == nil {
		obs = NoopObserver{}
	}

	filter := map[string]struct{}{}
	if len(opts.Members) > 0 {
		for _, m := range opts.Members {
			filter[m.OrgID+"\x00"+m.UserID] = struct{}{}
		}
	}

	ledger, err := sumUsageCostsPT(ctx, db, start, end, opts.Members)
	if err != nil {
		return nil, err
	}
	redisCounts, err := scanPersonalCounters(ctx, rds, now, monthKey, opts.Members)
	if err != nil {
		return nil, err
	}

	ids := map[personalKeyPair]struct{}{}
	for k := range ledger {
		ids[k] = struct{}{}
	}
	for k := range redisCounts {
		ids[k] = struct{}{}
	}
	ordered := make([]personalKeyPair, 0, len(ids))
	for k := range ids {
		ordered = append(ordered, k)
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].orgID != ordered[j].orgID {
			return ordered[i].orgID < ordered[j].orgID
		}
		return ordered[i].userID < ordered[j].userID
	})

	report := &PersonalReconcileReport{Month: monthKey}
	for _, k := range ordered {
		if len(filter) > 0 {
			if _, ok := filter[k.orgID+"\x00"+k.userID]; !ok {
				continue
			}
		}
		want := ledger[k]
		before := redisCounts[k]
		entry := PersonalReconcile{
			OrgID:             k.orgID,
			UserID:            k.userID,
			UsageCostsPTMicro: want,
			RedisBefore:       before,
			Diff:              before - want,
		}
		entry.Ratio = ReconcileRatio(entry.Diff, want)
		report.MembersChecked++
		if entry.Diff != 0 {
			report.DiffCount++
			if err := setMonthlyCounter(ctx, rds, PersonalQuotaKey(k.orgID, k.userID, now), want, expiry); err != nil {
				return report, fmt.Errorf("ratelimit: fix personal counter for %s/%s: %w", k.orgID, k.userID, err)
			}
			entry.Fixed = true
			report.FixedCount++
			report.Differences = append(report.Differences, entry)
			obs.Observe(Event{Kind: EventReconcileDiff, OrgID: k.orgID, UserID: k.userID, Diff: entry.Diff, Ratio: entry.Ratio})
			logc.Errorw(ctx, "personal quota reconciliation difference",
				logc.Field("org_id", k.orgID),
				logc.Field("user_id", k.userID),
				logc.Field("month", monthKey),
				logc.Field("redis", before),
				logc.Field("usage_costs_pt", want),
				logc.Field("diff", entry.Diff))
		}
		report.Members = append(report.Members, entry)
	}
	return report, nil
}

type personalKeyPair struct{ orgID, userID string }

// sumUsageCostsPT aggregates usage_costs.pt_micro per (org_id, user_id) for
// the half-open [start, end) UTC month, ignoring project-key rows
// (user_id IS NULL / ”).
func sumUsageCostsPT(ctx context.Context, db *sql.DB, start, end time.Time, members []PersonalMember) (map[personalKeyPair]int64, error) {
	query := `SELECT org_id, user_id, COALESCE(SUM(pt_micro), 0)::bigint FROM usage_costs
		WHERE event_time >= $1 AND event_time < $2 AND user_id IS NOT NULL AND user_id <> ''
		GROUP BY org_id, user_id`
	args := []any{start, end}
	if len(members) > 0 {
		orgs := make([]string, 0, len(members))
		users := make([]string, 0, len(members))
		for _, m := range members {
			orgs = append(orgs, m.OrgID)
			users = append(users, m.UserID)
		}
		query = `SELECT org_id, user_id, COALESCE(SUM(pt_micro), 0)::bigint FROM usage_costs
			WHERE event_time >= $1 AND event_time < $2 AND user_id IS NOT NULL AND user_id <> ''
			  AND (org_id, user_id) IN (SELECT * FROM unnest($3::text[], $4::text[]))
			GROUP BY org_id, user_id`
		args = append(args, orgs, users)
	}
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("ratelimit: sum usage_costs: %w", err)
	}
	defer rows.Close()
	out := map[personalKeyPair]int64{}
	for rows.Next() {
		var k personalKeyPair
		var total int64
		if err := rows.Scan(&k.orgID, &k.userID, &total); err != nil {
			return nil, fmt.Errorf("ratelimit: scan usage_costs sum: %w", err)
		}
		out[k] = total
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("ratelimit: iterate usage_costs sum: %w", err)
	}
	return out, nil
}

// scanPersonalCounters finds the members with a Redis quota:personal counter
// for the given yyyymm and reads their values.
func scanPersonalCounters(ctx context.Context, rds *redis.Redis, now time.Time, monthKey string, members []PersonalMember) (map[personalKeyPair]int64, error) {
	out := map[personalKeyPair]int64{}
	pattern := "quota:personal:*:*:" + monthKey
	suffix := ":" + monthKey
	prefix := "quota:personal:"
	var cursor uint64
	for {
		keys, next, err := rds.ScanCtx(ctx, cursor, pattern, 500)
		if err != nil {
			return nil, fmt.Errorf("ratelimit: scan personal quota keys: %w", err)
		}
		for _, k := range keys {
			// quota:personal:cfg:<org>:<user> never ends in :<yyyymm> after
			// trim; guard against the cfg key prefix anyway.
			if strings.HasPrefix(k, apikey.PersonalQuotaCachePrefix) {
				continue
			}
			rest := strings.TrimPrefix(k, prefix)
			rest = strings.TrimSuffix(rest, suffix)
			if rest == k || rest == "" {
				continue
			}
			idx := strings.LastIndex(rest, ":")
			if idx <= 0 || idx == len(rest)-1 {
				continue
			}
			pair := personalKeyPair{orgID: rest[:idx], userID: rest[idx+1:]}
			if pair.orgID == "" || pair.userID == "" {
				continue
			}
			out[pair] = 0
		}
		if next == 0 {
			break
		}
		cursor = next
	}
	if len(members) > 0 {
		want := map[personalKeyPair]struct{}{}
		for _, m := range members {
			want[personalKeyPair{orgID: m.OrgID, userID: m.UserID}] = struct{}{}
		}
		for k := range out {
			if _, ok := want[k]; !ok {
				delete(out, k)
			}
		}
	}
	for k := range out {
		v, err := rds.GetCtx(ctx, PersonalQuotaKey(k.orgID, k.userID, now))
		if err != nil {
			return nil, fmt.Errorf("ratelimit: read personal counter for %s/%s: %w", k.orgID, k.userID, err)
		}
		if v == "" {
			continue
		}
		n, ok := toInt64(v)
		if !ok {
			n = 0
		}
		out[k] = n
	}
	return out, nil
}
