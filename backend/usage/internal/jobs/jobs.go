// Package jobs schedules the usage deployment unit's periodic tasks
// (docs/implementation-plan.md IMP-12, docs/operations/deployment.md §2.1):
//
//   - daily rebuild of yesterday-and-earlier day buckets (T-MT-06);
//   - daily monthly-quota reconciliation (ratelimit.ReconcileMonthlyQuota,
//     T-QL-09) with difference alerts;
//   - retention cleanup (T-MT-07, T-AUD-12) and upcoming metering partition
//     provisioning;
//   - daily catalog/Router probe (T-CAT-04).
//
// Every task is callable directly with an injected clock for tests
// (testing-strategy.md §2.3). The scheduled runner serialises across replicas
// with a PostgreSQL advisory lock (multi-replica safe; deployment.md §2.1).
package jobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/metering"
	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
	"github.com/poorCode/sass-platform/backend/usage/internal/probe"
	"github.com/poorCode/sass-platform/backend/usage/internal/rebuild"
	"github.com/poorCode/sass-platform/backend/usage/internal/retention"
	"github.com/zeromicro/go-zero/core/logc"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// DefaultDailyLockKey is the PostgreSQL advisory lock key serialising the daily
// jobs across usage replicas (arbitrary fixed constant; distinct from
// partition.MaintenanceLockKey).
const DefaultDailyLockKey int64 = 0x5a55534147454a00 // "ZUSAGEJ\0"

// Config configures the scheduled jobs.
type Config struct {
	// Clock is the time source (nil = clock.System{}).
	Clock clock.Clock
	// LookbackDays is how many past days the rebuild recomputes (default 7).
	LookbackDays int
	// ProbeEndpoints / ProbeToken / ProbeTokenHeader configure the daily
	// catalog probe. Empty endpoints disables the probe.
	ProbeEndpoints   []string
	ProbeToken       string
	ProbeTokenHeader string
	// ProbeTimeout bounds each probe HTTP call (default 10s).
	ProbeTimeout time.Duration
	// Observer receives metering signals for metrics/alerting (reconcile diff,
	// rebuild, catalog mismatch).
	Observer metering.Observer
	// ReconcileProjectIDs restricts monthly-quota reconciliation to these
	// projects (nil/empty = every project; used in tests to isolate from the
	// shared Redis).
	ReconcileProjectIDs []string
	// ReconcilePersonal restricts the personal-quota reconciliation to these
	// members (nil/empty = every member in usage_costs or with a personal
	// counter key; tests use it to isolate the shared Redis).
	ReconcilePersonal []ratelimit.PersonalMember
	// LockKey is the advisory lock key (default DefaultDailyLockKey).
	LockKey int64
	// Interval is how often Run triggers RunDaily (default 24h).
	Interval time.Duration
}

func (c *Config) applyDefaults() {
	if c.Clock == nil {
		c.Clock = clock.System{}
	}
	if c.LookbackDays <= 0 {
		c.LookbackDays = 7
	}
	if c.ProbeTimeout <= 0 {
		c.ProbeTimeout = 10 * time.Second
	}
	if c.Observer == nil {
		c.Observer = metering.NoopObserver{}
	}
	if c.LockKey == 0 {
		c.LockKey = DefaultDailyLockKey
	}
	if c.Interval <= 0 {
		c.Interval = 24 * time.Hour
	}
}

// DailyReport is the outcome of one RunDaily.
type DailyReport struct {
	// Skipped is true when another replica held the advisory lock.
	Skipped bool
	// Now is the UTC time the run used.
	Now time.Time
	// Rebuild is the rebuild report (nil when skipped).
	Rebuild *rebuild.Report
	// Reconcile is the monthly-quota reconciliation report (nil when skipped).
	Reconcile *ratelimit.ReconcileReport
	// PersonalReconcile is the personal-quota reconciliation report (nil when
	// skipped; T-PQ-05).
	PersonalReconcile *ratelimit.PersonalReconcileReport
	// Retention is the retention cleanup report (nil when skipped).
	Retention *retention.Report
	// Probe is the catalog probe report (nil when probe is disabled or
	// skipped).
	Probe *probe.Report
}

// Runner runs the scheduled jobs.
type Runner struct {
	db  *sql.DB
	rds *redis.Redis
	cfg Config
}

// New builds a Runner.
func New(db *sql.DB, rds *redis.Redis, cfg Config) *Runner {
	cfg.applyDefaults()
	return &Runner{db: db, rds: rds, cfg: cfg}
}

// Run triggers RunDaily on cfg.Interval until ctx is cancelled. The first run
// happens at startup (a restarted pod does not wait a full day).
func (r *Runner) Run(ctx context.Context) error {
	run := func() {
		rctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
		defer cancel()
		rep, err := r.RunDaily(rctx)
		if err != nil {
			if ctx.Err() == nil {
				logc.Errorw(ctx, "usage jobs: daily run failed", logc.Field("error", err))
			}
			return
		}
		if rep.Skipped {
			return
		}
		dropped := 0
		if rep.Retention != nil {
			dropped = len(rep.Retention.DroppedPartitions)
		}
		logc.Infow(ctx, "usage jobs: daily run complete",
			logc.Field("now", rep.Now.Format(time.RFC3339)),
			logc.Field("rebuild_days", len(rep.Rebuild.Days)),
			logc.Field("reconcile_checked", rep.Reconcile.ProjectsChecked),
			logc.Field("reconcile_fixed", rep.Reconcile.FixedCount),
			logc.Field("personal_reconcile_fixed", rep.PersonalReconcile.FixedCount),
			logc.Field("dropped_partitions", dropped))
	}
	run()
	t := time.NewTicker(r.cfg.Interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
			run()
		}
	}
}

// RunDaily runs one pass of all daily tasks under a PostgreSQL advisory lock
// so multiple replicas do not duplicate work. It is the direct test entry
// point (with an injected clock). A rebuild/reconcile/probe error stops the
// run and is returned; retention cleanup errors are non-fatal (reported via
// SignalRetention, the run continues); individual probe mismatches and
// reconciliation differences are reported in the reports/observer, not as
// errors.
func (r *Runner) RunDaily(ctx context.Context) (DailyReport, error) {
	rep := DailyReport{Now: r.cfg.Clock.Now().UTC()}
	if r.db == nil {
		return rep, errors.New("jobs: nil database")
	}

	conn, err := r.db.Conn(ctx)
	if err != nil {
		return rep, fmt.Errorf("jobs: acquire lock connection: %w", err)
	}
	defer func() { _ = conn.Close() }()
	var locked bool
	if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock($1)`, r.cfg.LockKey).Scan(&locked); err != nil {
		return rep, fmt.Errorf("jobs: acquire advisory lock: %w", err)
	}
	if !locked {
		rep.Skipped = true
		return rep, nil
	}
	defer func() {
		_, _ = conn.ExecContext(context.Background(), `SELECT pg_advisory_unlock($1)`, r.cfg.LockKey)
	}()

	now := rep.Now
	// 1. Ensure upcoming metering partitions exist before any writes.
	if _, err := retention.EnsureUpcomingMeteringPartitions(ctx, r.db, now); err != nil {
		return rep, err
	}

	// 2. Daily rebuild of yesterday and earlier day buckets (T-MT-06).
	rb, err := rebuild.BeforeAndEarlier(ctx, r.db, now, r.cfg.LookbackDays)
	if err != nil {
		return rep, fmt.Errorf("jobs: rebuild: %w", err)
	}
	rep.Rebuild = &rb
	r.cfg.Observer.Observe(metering.Signal{Kind: metering.SignalRebuild, Count: rb.Rows, Time: now})

	// 3. Monthly quota reconciliation (T-QL-09). The observer is wrapped so
	// differences also emit the shared metering signal.
	var reconcileObs ratelimit.Observer = ratelimit.NoopObserver{}
	if r.rds != nil {
		reconcileObs = ratelimit.ObserverFunc(func(e ratelimit.Event) {
			if e.Kind == ratelimit.EventReconcileDiff {
				r.cfg.Observer.Observe(metering.Signal{
					Kind: metering.SignalReconcileDiff, ProjectID: e.ProjectID, OrgID: e.OrgID, UserID: e.UserID,
					Count: e.Diff, Ratio: e.Ratio, Time: r.cfg.Clock.Now().UTC(),
				})
			}
		})
	}
	rec, err := ratelimit.ReconcileMonthlyQuota(ctx, r.db, r.rds, ratelimit.ReconcileOptions{
		Clock:      r.cfg.Clock,
		Observer:   reconcileObs,
		ProjectIDs: r.cfg.ReconcileProjectIDs,
	})
	if err != nil {
		return rep, fmt.Errorf("jobs: reconcile monthly quota: %w", err)
	}
	rep.Reconcile = rec

	// 3b. Personal quota reconciliation (T-PQ-05): correct each member's
	// Redis personal pt counter from the usage_costs pt ledger.
	prec, err := ratelimit.ReconcilePersonalQuota(ctx, r.db, r.rds, ratelimit.ReconcilePersonalOptions{
		Clock:    r.cfg.Clock,
		Observer: reconcileObs,
		Members:  r.cfg.ReconcilePersonal,
	})
	if err != nil {
		return rep, fmt.Errorf("jobs: reconcile personal quota: %w", err)
	}
	rep.PersonalReconcile = prec

	// 4. Retention cleanup (T-MT-07, T-AUD-12). Errors are non-fatal: a
	// failed cleanup (e.g. DROP lacking privilege if the Pod connects with the
	// app role) is reported via SignalRetention and logged, but the daily run
	// still continues to the catalog probe below. Partition DROP in
	// staging/prod is owned by the migration/owner role via
	// `/app/migrate partition` (runbook.md §3.6); Cleanup itself already
	// degrades gracefully on a permission-denied DROP.
	ret, retErr := retention.Cleanup(ctx, r.db, now)
	if retErr != nil {
		logc.Errorw(ctx, "usage jobs: retention cleanup failed",
			logc.Field("error", retErr))
		r.cfg.Observer.Observe(metering.Signal{
			Kind: metering.SignalRetention, Detail: "error: " + retErr.Error(), Time: now,
		})
	} else {
		rep.Retention = &ret
		for _, d := range ret.DroppedPartitions {
			logc.Infow(ctx, "usage jobs: retention dropped partition",
				logc.Field("table", d.Table), logc.Field("partition", d.Name),
				logc.Field("from", d.From.UTC().Format(time.RFC3339)),
				logc.Field("to", d.To.UTC().Format(time.RFC3339)))
		}
		detail := fmt.Sprintf("sessions=%d ops_sessions=%d reset_tokens=%d invitations=%d users=%d exports=%d",
			ret.Sessions, ret.OpsSessions, ret.PasswordResetTokens, ret.Invitations, ret.Users, ret.UsageExports)
		if ret.PartitionDropSkipped != "" {
			detail += " partition_drop_skipped=" + ret.PartitionDropSkipped
		}
		r.cfg.Observer.Observe(metering.Signal{
			Kind:   metering.SignalRetention,
			Count:  int64(len(ret.DroppedPartitions)),
			Detail: detail,
			Time:   now,
		})
	}

	// 5. Daily catalog probe (T-CAT-04) — disabled when no Router endpoints are
	// configured.
	if len(r.cfg.ProbeEndpoints) > 0 {
		p := probe.New(r.db, probe.Config{
			Endpoints:    r.cfg.ProbeEndpoints,
			ServiceToken: r.cfg.ProbeToken,
			TokenHeader:  r.cfg.ProbeTokenHeader,
			Timeout:      r.cfg.ProbeTimeout,
			Observer: func(m probe.Mismatch) {
				r.cfg.Observer.Observe(metering.Signal{
					Kind: metering.SignalCatalogMismatch, RequestID: m.ModelID,
					Detail: m.Reason, Count: int64(m.HTTPStatus), Time: r.cfg.Clock.Now().UTC(),
				})
			},
		})
		pr, err := p.Run(ctx)
		if err != nil {
			return rep, fmt.Errorf("jobs: catalog probe: %w", err)
		}
		rep.Probe = &pr
	}
	return rep, nil
}
