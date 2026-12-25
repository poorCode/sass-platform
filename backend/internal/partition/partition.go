// Package partition manages the monthly RANGE partitions of the metering and
// audit tables (docs/operations/audit-and-privacy.md §3.1,
// docs/data/metering-model.md §7, ADR-0005, ADR-0022).
//
// Partitions are never created automatically on write: a write outside every
// existing partition fails loudly and is covered by operational alerting.
// This package is the scheduled job skeleton carried by the usage deployment
// unit: call Maintain (or EnsureUpcoming and DropExpired separately) from the
// job runner.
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

// Policy describes one partitioned table and its retention.
type Policy struct {
	// Table is the partitioned parent table name.
	Table string
	// RetentionMonths is the retention from bucket end in calendar months
	// (24 for metering details, aggregates and audit events).
	RetentionMonths int
	// RetentionDays is the retention from bucket end in days (90 for call
	// records); used instead of RetentionMonths when non-zero.
	RetentionDays int
	// Restricted marks append-only tables: the application role sass_app gets
	// only INSERT and SELECT on new partitions.
	Restricted bool
}

var policies = []Policy{
	{Table: "usage_events", RetentionMonths: 24, Restricted: true},
	{Table: "call_records", RetentionDays: 90, Restricted: true},
	{Table: "usage_aggregates", RetentionMonths: 24},
	{Table: "audit_events", RetentionMonths: 24, Restricted: true},
	{Table: "ops_audit_events", RetentionMonths: 24, Restricted: true},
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

// Dropped describes one expired partition that was dropped.
type Dropped struct {
	Table     string
	Partition string
	From      time.Time
	To        time.Time
}

// Result summarises one maintenance run.
type Result struct {
	Created []string
	Dropped []Dropped
}

// Maintain is the scheduled job body: it provisions the current and next month
// partitions of every managed table and drops expired partitions. The caller
// (the usage deployment unit) records the result in the operational log.
func Maintain(ctx context.Context, db *sql.DB, now time.Time) (Result, error) {
	created, err := EnsureUpcoming(ctx, db, now)
	if err != nil {
		return Result{}, err
	}
	dropped, err := DropExpired(ctx, db, now)
	if err != nil {
		return Result{Created: created}, err
	}
	return Result{Created: created, Dropped: dropped}, nil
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

	// The migration sets default privileges for tables created by the
	// migration role, which do not apply when this job runs as a different
	// role. Grant sass_app the same access explicitly: INSERT/SELECT only on
	// append-only tables, full read/write on aggregates.
	if p.Restricted {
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
// before the retention cutoff (retention is measured from bucket end). The
// returned records identify each dropped partition and its range so the
// caller can log them.
func DropExpired(ctx context.Context, db *sql.DB, now time.Time) ([]Dropped, error) {
	now = now.UTC()
	var dropped []Dropped
	for _, p := range policies {
		cutoff := retentionCutoff(p, now)
		parts, err := listPartitions(ctx, db, p.Table)
		if err != nil {
			return dropped, fmt.Errorf("list partitions of %s: %w", p.Table, err)
		}
		for _, part := range parts {
			if part.to.After(cutoff) {
				continue
			}
			if _, err := db.ExecContext(ctx, fmt.Sprintf("DROP TABLE IF EXISTS %s", quoteIdent(part.name))); err != nil {
				return dropped, fmt.Errorf("drop partition %s: %w", part.name, err)
			}
			dropped = append(dropped, Dropped{
				Table:     p.Table,
				Partition: part.name,
				From:      part.from,
				To:        part.to,
			})
		}
	}
	return dropped, nil
}

func retentionCutoff(p Policy, now time.Time) time.Time {
	if p.RetentionDays > 0 {
		return now.AddDate(0, 0, -p.RetentionDays)
	}
	return now.AddDate(0, -p.RetentionMonths, 0)
}

type partitionInfo struct {
	name string
	from time.Time
	to   time.Time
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
		if err := rows.Scan(&pi.name, &pi.from, &pi.to); err != nil {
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
