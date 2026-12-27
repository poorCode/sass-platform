// Package partition manages the monthly RANGE partitions of the metering and
// audit tables (docs/operations/audit-and-privacy.md §3.1,
// docs/data/metering-model.md §7, ADR-0005, ADR-0022).
//
// Partitions are never created automatically on write: a write outside every
// existing partition fails loudly and is covered by operational alerting.
// This package is the scheduled job skeleton carried by the usage deployment
// unit: Maintain is safe to call from multiple replicas (it serialises on a
// PostgreSQL advisory lock) and returns the created/dropped partitions plus a
// pre-expiry warning list for the caller to log.
package partition

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// MaintenanceLockKey is the PostgreSQL advisory lock key that serialises
// partition maintenance across replicas (arbitrary fixed constant).
const MaintenanceLockKey int64 = 0x5a55504152544d00 // "ZUPARM\0"

// ExpiryWarningWindow is how far before a partition ends the maintenance
// result lists it as expiring soon (docs/operations/audit-and-privacy.md §3.1:
// warn about upcoming expiry before it happens).
const ExpiryWarningWindow = 7 * 24 * time.Hour

// Retention is how long a partition is kept, measured from its bucket end.
// Months takes precedence when non-zero; Days is used otherwise (call records
// are kept 90 days).
type Retention struct {
	Months int
	Days   int
}

// cutoff returns the instant at or before which a partition is expired.
func (r Retention) cutoff(now time.Time) time.Time {
	if r.Months > 0 {
		return now.AddDate(0, -r.Months, 0)
	}
	return now.AddDate(0, 0, -r.Days)
}

// Policy describes one partitioned table and its retention.
type Policy struct {
	// Table is the partitioned parent table name.
	Table string
	// Retention is the retention measured from bucket end.
	Retention Retention
	// AppendOnly marks tables where the application role sass_app gets only
	// INSERT and SELECT on new partitions.
	AppendOnly bool
}

var policies = []Policy{
	{Table: "usage_events", Retention: Retention{Months: 24}, AppendOnly: true},
	{Table: "call_records", Retention: Retention{Days: 90}, AppendOnly: true},
	{Table: "usage_aggregates", Retention: Retention{Months: 24}},
	{Table: "usage_costs", Retention: Retention{Months: 24}, AppendOnly: true},
	{Table: "audit_events", Retention: Retention{Months: 24}, AppendOnly: true},
	{Table: "ops_audit_events", Retention: Retention{Months: 24}, AppendOnly: true},
}

// Tables returns the partitioned parent tables managed by this package.
func Tables() []string {
	out := make([]string, len(policies))
	for i, p := range policies {
		out[i] = p.Table
	}
	return out
}

func policyFor(table string) (Policy, bool) {
	for _, p := range policies {
		if p.Table == table {
			return p, true
		}
	}
	return Policy{}, false
}

// IsPermissionDenied reports whether err is PostgreSQL insufficient_privilege
// (SQLSTATE 42501): the connected role lacks DDL privileges (e.g. the
// least-privilege application role cannot CREATE/DROP partitions).
func IsPermissionDenied(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "42501"
}

// Partition identifies one child partition and its [From, To) range.
type Partition struct {
	Table string
	Name  string
	From  time.Time
	To    time.Time
}

// Result summarises one maintenance run.
type Result struct {
	// Skipped is true when another replica held the maintenance lock and this
	// run did nothing.
	Skipped bool
	// Created lists the partitions created by this run.
	Created []string
	// Dropped lists the expired partitions dropped by this run.
	Dropped []Partition
	// Expiring lists partitions that end within ExpiryWarningWindow of now.
	Expiring []Partition
}

// Maintain is the scheduled job body: it provisions the current and next month
// partitions of every managed table, drops expired partitions (and prunes
// their dedup keys) and reports partitions expiring soon. Concurrent callers
// are serialised by a PostgreSQL advisory lock; a replica that cannot take the
// lock returns Result{Skipped: true}. The caller (the usage deployment unit)
// records the result in the operational log.
func Maintain(ctx context.Context, db *sql.DB, now time.Time) (Result, error) {
	now = now.UTC()

	conn, err := db.Conn(ctx)
	if err != nil {
		return Result{}, fmt.Errorf("acquire maintenance connection: %w", err)
	}
	defer func() { _ = conn.Close() }()

	var locked bool
	if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock($1)`, MaintenanceLockKey).Scan(&locked); err != nil {
		return Result{}, fmt.Errorf("acquire maintenance lock: %w", err)
	}
	if !locked {
		return Result{Skipped: true}, nil
	}
	defer func() {
		_, _ = conn.ExecContext(context.Background(), `SELECT pg_advisory_unlock($1)`, MaintenanceLockKey)
	}()

	created, err := EnsureUpcoming(ctx, db, now)
	if err != nil {
		return Result{}, err
	}
	dropped, err := DropExpired(ctx, db, now)
	if err != nil {
		return Result{Created: created}, err
	}
	expiring, err := ExpiringSoon(ctx, db, now)
	if err != nil {
		return Result{Created: created, Dropped: dropped}, err
	}
	return Result{Created: created, Dropped: dropped, Expiring: expiring}, nil
}

// EnsureUpcoming creates the monthly partitions for the month of now and the
// following month for every managed table. It returns the names of the
// partitions it created (already existing ones are skipped).
func EnsureUpcoming(ctx context.Context, db *sql.DB, now time.Time) ([]string, error) {
	now = now.UTC()
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	next := month.AddDate(0, 1, 0)

	var created []string
	for _, p := range policies {
		for _, m := range []time.Time{month, next} {
			name, err := ensureMonth(ctx, db, p, m)
			if err != nil {
				return created, fmt.Errorf("ensure %s partition for %s: %w", p.Table, m.Format("2006-01"), err)
			}
			if name != "" {
				created = append(created, name)
			}
		}
	}
	return created, nil
}

// EnsureMonth creates the monthly partition of table covering month if it does
// not exist yet, and reports whether it created the partition.
func EnsureMonth(ctx context.Context, db *sql.DB, table string, month time.Time) (bool, error) {
	p, ok := policyFor(table)
	if !ok {
		return false, fmt.Errorf("partition: unknown partitioned table %q", table)
	}
	name, err := ensureMonth(ctx, db, p, month)
	if err != nil {
		return false, err
	}
	return name != "", nil
}

// ensureMonth returns the created partition name, or "" when it already exists.
func ensureMonth(ctx context.Context, db *sql.DB, p Policy, month time.Time) (string, error) {
	month = month.UTC()
	lo := time.Date(month.Year(), month.Month(), 1, 0, 0, 0, 0, time.UTC)
	hi := lo.AddDate(0, 1, 0)
	name := fmt.Sprintf("%s_%s", p.Table, lo.Format("2006_01"))

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()

	ddl := fmt.Sprintf(
		`CREATE TABLE %s PARTITION OF %s FOR VALUES FROM (%s) TO (%s)`,
		quoteIdent(name), quoteIdent(p.Table), quoteLiteral(lo), quoteLiteral(hi),
	)
	_, err = tx.ExecContext(ctx, ddl)
	if err != nil {
		var pgErr *pgconn.PgError
		// The partition already exists (possibly created concurrently by
		// another instance); treat as a no-op.
		if errors.As(err, &pgErr) && pgErr.Code == "42P07" {
			return "", nil
		}
		return "", err
	}

	// The migration's default privileges only apply to tables created by the
	// migration role, which may differ from the role running this job. Grant
	// sass_app the same access explicitly: INSERT/SELECT only on append-only
	// tables, full read/write on aggregates.
	if p.AppendOnly {
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(
			`REVOKE ALL ON %s FROM sass_app`, quoteIdent(name))); err != nil {
			return "", err
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(
			`GRANT SELECT, INSERT ON %s TO sass_app`, quoteIdent(name))); err != nil {
			return "", err
		}
	} else {
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(
			`GRANT SELECT, INSERT, UPDATE, DELETE ON %s TO sass_app`, quoteIdent(name))); err != nil {
			return "", err
		}
	}

	if err := tx.Commit(); err != nil {
		return "", err
	}
	return name, nil
}

// DropExpired drops every partition of the managed tables whose end is at or
// before the retention cutoff (retention is measured from bucket end). For the
// metering detail tables the matching rows in the dedup registries
// (usage_event_keys / call_record_keys) are pruned as well so the registries
// stay bounded by retention. The returned records identify each dropped
// partition and its range so the caller can log them.
func DropExpired(ctx context.Context, db *sql.DB, now time.Time) ([]Partition, error) {
	return dropExpired(ctx, db, now, nil)
}

// DropExpiredTables drops expired partitions only for the named tables (a
// subset of Tables()). It is used by the usage deployment unit's retention
// job, which must not touch the audit tables (docs/operations/audit-and-
// privacy.md §5: audit partitions are handled separately).
func DropExpiredTables(ctx context.Context, db *sql.DB, now time.Time, tables ...string) ([]Partition, error) {
	want := map[string]bool{}
	for _, t := range tables {
		if _, ok := policyFor(t); !ok {
			return nil, fmt.Errorf("partition: unknown partitioned table %q", t)
		}
		want[t] = true
	}
	return dropExpired(ctx, db, now, want)
}

func dropExpired(ctx context.Context, db *sql.DB, now time.Time, only map[string]bool) ([]Partition, error) {
	now = now.UTC()
	var dropped []Partition
	for _, p := range policies {
		if only != nil && !only[p.Table] {
			continue
		}
		cutoff := p.Retention.cutoff(now)
		parts, err := listPartitions(ctx, db, p.Table)
		if err != nil {
			return dropped, fmt.Errorf("list partitions of %s: %w", p.Table, err)
		}
		for _, part := range parts {
			if part.To.After(cutoff) {
				continue
			}
			if _, err := db.ExecContext(ctx, fmt.Sprintf("DROP TABLE IF EXISTS %s", quoteIdent(part.Name))); err != nil {
				return dropped, fmt.Errorf("drop partition %s: %w", part.Name, err)
			}
			if err := pruneDedupKeys(ctx, db, p.Table, part.To); err != nil {
				return dropped, err
			}
			dropped = append(dropped, Partition{Table: p.Table, Name: part.Name, From: part.From, To: part.To})
		}
	}
	return dropped, nil
}

// pruneDedupKeys removes dedup registry rows whose detail partition has just
// been dropped (time before the dropped partition's end).
func pruneDedupKeys(ctx context.Context, db *sql.DB, table string, before time.Time) error {
	var query string
	switch table {
	case "usage_events":
		query = `DELETE FROM usage_event_keys WHERE event_time < $1`
	case "call_records":
		query = `DELETE FROM call_record_keys WHERE recorded_at < $1`
	default:
		return nil
	}
	if _, err := db.ExecContext(ctx, query, before); err != nil {
		return fmt.Errorf("prune %s dedup keys: %w", table, err)
	}
	return nil
}

// ExpiringSoon returns the partitions of every managed table whose range ends
// within ExpiryWarningWindow of now (but that have not expired yet).
func ExpiringSoon(ctx context.Context, db *sql.DB, now time.Time) ([]Partition, error) {
	now = now.UTC()
	limit := now.Add(ExpiryWarningWindow)
	var out []Partition
	for _, p := range policies {
		parts, err := listPartitions(ctx, db, p.Table)
		if err != nil {
			return out, fmt.Errorf("list partitions of %s: %w", p.Table, err)
		}
		for _, part := range parts {
			if part.To.After(now) && !part.To.After(limit) {
				out = append(out, Partition{Table: p.Table, Name: part.Name, From: part.From, To: part.To})
			}
		}
	}
	return out, nil
}

type partitionInfo struct {
	Name string
	From time.Time
	To   time.Time
}

func listPartitions(ctx context.Context, db *sql.DB, parent string) ([]partitionInfo, error) {
	const query = `
		SELECT c.relname,
		       substring(pg_get_expr(c.relpartbound, c.oid) FROM 'FROM \(''([^'']+)''\)')::timestamptz,
		       substring(pg_get_expr(c.relpartbound, c.oid) FROM 'TO \(''([^'']+)''\)')::timestamptz
		FROM pg_inherits i
		JOIN pg_class c ON c.oid = i.inhrelid
		WHERE i.inhparent = $1::regclass
		ORDER BY c.relname`
	rows, err := db.QueryContext(ctx, query, parent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []partitionInfo
	for rows.Next() {
		var pi partitionInfo
		if err := rows.Scan(&pi.Name, &pi.From, &pi.To); err != nil {
			return nil, err
		}
		out = append(out, pi)
	}
	return out, rows.Err()
}

func quoteIdent(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

func quoteLiteral(t time.Time) string {
	return `'` + t.UTC().Format("2006-01-02 15:04:05+00") + `'::timestamptz`
}
