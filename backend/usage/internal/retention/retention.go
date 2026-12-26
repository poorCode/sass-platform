// Package retention implements the usage deployment unit's scheduled retention
// cleanup (docs/data/metering-model.md §7, docs/operations/audit-and-privacy.md
// §5, T-MT-07, T-AUD-12, T-AUD-13):
//
//   - metering partitions: call_records 90 days, usage_events and
//     usage_aggregates 24 months (whole-month partition DROP from the bucket
//     end via internal/partition; the dedup registries are pruned alongside);
//   - sessions / ops_sessions: expired or revoked + 30 days;
//   - password_reset_tokens: expired or used + 7 days;
//   - invitations: terminal (accepted/revoked/expired) + 90 days, or
//     pending and expired + 90 days;
//   - users: soft-deleted + 30 days (hard delete; cascades their sessions,
//     reset tokens, memberships, identities).
//
// Audit tables (audit_events, ops_audit_events) are deliberately NOT touched
// by this job — they are partitioned and expired by the platform partition
// job (partition.Maintain / cmd/migrate partition). Metering facts are never
// deleted because a tenant is deleted (ADR-0002).
package retention

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/partition"
)

// Retention windows (docs/operations/audit-and-privacy.md §5).
const (
	SessionRetention            = 30 * 24 * time.Hour
	OpsSessionRetention         = 30 * 24 * time.Hour
	PasswordResetTokenRetention = 7 * 24 * time.Hour
	InvitationRetention         = 90 * 24 * time.Hour
	UserSoftDeleteRetention     = 30 * 24 * time.Hour
)

// Report summarises one Cleanup run (recorded to the operational log by the
// caller and returned for tests).
type Report struct {
	// Now is the UTC time the run used as its reference.
	Now time.Time
	// DroppedPartitions lists the expired metering partitions dropped.
	DroppedPartitions []partition.Partition
	// Sessions, OpsSessions, PasswordResetTokens, Invitations, Users are the
	// rows deleted per table.
	Sessions            int64
	OpsSessions         int64
	PasswordResetTokens int64
	Invitations         int64
	Users               int64
}

// Cleanup runs every retention rule against db relative to now (UTC) and
// returns what was removed. It is idempotent.
//
// Note: dropping partitions requires DDL privileges (the migration/owner
// role); the application role sass_app has INSERT/SELECT on the append-only
// detail tables and cannot DROP. In tests the Prometheus test user is the
// migration role (superuser `sass`), so DROP succeeds. The DEPLOYED usage
// binary must use a role with DROP on the metering partitions (deployment
// docs: migration/cleanup role) or delegate the partition step to
// `cmd/migrate partition`.
func Cleanup(ctx context.Context, db *sql.DB, now time.Time) (Report, error) {
	if db == nil {
		return Report{}, fmt.Errorf("retention: nil database")
	}
	now = now.UTC()
	rep := Report{Now: now}

	// 1. Metering partition DROPs (call_records 90d; usage_events /
	// usage_aggregates 24 months from bucket end). Audit tables excluded.
	dropped, err := partition.DropExpiredTables(ctx, db, now,
		"usage_events", "call_records", "usage_aggregates")
	if err != nil {
		return rep, fmt.Errorf("retention: drop expired metering partitions: %w", err)
	}
	rep.DroppedPartitions = dropped

	// 2. Short-lived PII rows.
	if rep.Sessions, err = deleteCount(ctx, db, `
		DELETE FROM sessions
		WHERE (revoked_at IS NOT NULL AND revoked_at < $1)
		   OR (revoked_at IS NULL AND LEAST(idle_expires_at, absolute_expires_at) < $1)`,
		now.Add(-SessionRetention)); err != nil {
		return rep, fmt.Errorf("retention: clean sessions: %w", err)
	}
	if rep.OpsSessions, err = deleteCount(ctx, db, `
		DELETE FROM ops_sessions
		WHERE (revoked_at IS NOT NULL AND revoked_at < $1)
		   OR (revoked_at IS NULL AND LEAST(idle_expires_at, absolute_expires_at) < $1)`,
		now.Add(-OpsSessionRetention)); err != nil {
		return rep, fmt.Errorf("retention: clean ops_sessions: %w", err)
	}
	if rep.PasswordResetTokens, err = deleteCount(ctx, db, `
		DELETE FROM password_reset_tokens
		WHERE (used_at IS NULL AND expires_at < $1)
		   OR (used_at IS NOT NULL AND used_at < $1)`,
		now.Add(-PasswordResetTokenRetention)); err != nil {
		return rep, fmt.Errorf("retention: clean password_reset_tokens: %w", err)
	}
	// Invitations: terminal rows 90 days after their terminal timestamp, and
	// pending rows that already expired 90 days ago (nothing flips a pending
	// row to status='expired', so without this clause an expired invitation
	// would stay forever; audit-and-privacy.md §5 "已接受/撤销/过期后 90 天").
	if rep.Invitations, err = deleteCount(ctx, db, `
		DELETE FROM invitations
		WHERE (status IN ('accepted', 'revoked', 'expired')
		       AND COALESCE(accepted_at, updated_at) < $1)
		   OR (status = 'pending' AND expires_at < $1)`,
		now.Add(-InvitationRetention)); err != nil {
		return rep, fmt.Errorf("retention: clean invitations: %w", err)
	}
	// Users hard delete last: cascades their sessions / reset tokens / etc.
	if rep.Users, err = deleteCount(ctx, db, `
		DELETE FROM users WHERE deleted_at IS NOT NULL AND deleted_at < $1`,
		now.Add(-UserSoftDeleteRetention)); err != nil {
		return rep, fmt.Errorf("retention: clean users: %w", err)
	}
	return rep, nil
}

func deleteCount(ctx context.Context, db *sql.DB, query string, args ...any) (int64, error) {
	res, err := db.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// EnsureUpcomingMeteringPartitions provisions the current and next month
// partitions for the three metering tables (not audit tables). The usage
// scheduled job runs this before its daily work so a month rollover never
// hits a missing partition.
func EnsureUpcomingMeteringPartitions(ctx context.Context, db *sql.DB, now time.Time) ([]string, error) {
	if db == nil {
		return nil, fmt.Errorf("retention: nil database")
	}
	now = now.UTC()
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	next := month.AddDate(0, 1, 0)
	var created []string
	for _, table := range []string{"usage_events", "call_records", "usage_aggregates"} {
		for _, m := range []time.Time{month, next} {
			ok, err := partition.EnsureMonth(ctx, db, table, m)
			if err != nil {
				return created, fmt.Errorf("retention: ensure %s partition for %s: %w", table, m.Format("2006-01"), err)
			}
			if ok {
				created = append(created, fmt.Sprintf("%s_%s", table, m.Format("2006_01")))
			}
		}
	}
	return created, nil
}
