package ops

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/audit"
	"github.com/poorCode/sass-platform/backend/internal/tenant"
	"github.com/zeromicro/go-zero/core/logx"
)

// QuotaCacheKeyPrefix is the Redis key prefix for the effective-quota cache
// (quota:cfg:<project_id>), matching internal/ratelimit.InvalidateQuota /
// ratelimit.QuotaCacheKey (IMP-09). PATCH /projects/:id/quota deletes it after
// commit so the change takes effect immediately for new requests
// (docs/data/quota-and-rate-limit.md §7, docs/architecture/ops-console.md
// §4.5).
const QuotaCacheKeyPrefix = "quota:cfg:"

// Quota is the effective quota of a project plus its optimistic-lock version
// and the last-30-day peak daily usage (ops-console §4.2).
type Quota struct {
	RPM               int
	TPM               int64
	Concurrency       int
	MonthlyTokenQuota int64
	ProjectVersion    int64
	PeakRequests30d   int64
	PeakTokens30d     int64
}

// PatchQuotaInput is PATCH /ops/api/projects/:id/quota.
type PatchQuotaInput struct {
	ProjectID         string
	RPM               int
	TPM               int64
	Concurrency       int
	MonthlyTokenQuota int64
	ProjectVersion    int64
}

// GetProjectQuota returns the project's effective quota (its quotas row, or
// the platform defaults when none exists), the project's optimistic-lock
// version and the peak daily requests/tokens over the last 30 days.
func (s *Service) GetProjectQuota(ctx context.Context, projectID string) (*Quota, error) {
	var version int64
	err := s.db.QueryRowContext(ctx, `SELECT version FROM projects WHERE id = $1 AND deleted_at IS NULL`, projectID).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NotFound()
	}
	if err != nil {
		return nil, fmt.Errorf("ops get quota: load project: %w", err)
	}
	q := &Quota{
		RPM:               DefaultRPM,
		TPM:               DefaultTPM,
		Concurrency:       DefaultConcurrency,
		MonthlyTokenQuota: DefaultMonthlyTokenQuota,
		ProjectVersion:    version,
	}
	err = s.db.QueryRowContext(ctx, `SELECT rpm, tpm, concurrency, monthly_token_quota FROM quotas WHERE project_id = $1`, projectID).
		Scan(&q.RPM, &q.TPM, &q.Concurrency, &q.MonthlyTokenQuota)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("ops get quota: load quotas: %w", err)
	}
	now := s.clk.Now()
	q.PeakRequests30d, q.PeakTokens30d, err = s.peakUsage30d(ctx, projectID, now)
	if err != nil {
		return nil, err
	}
	return q, nil
}

// peakUsage30d returns the maximum daily requests and tokens for a project
// across UTC days in the last 30 days, summed across API keys/models per day
// from usage_aggregates (day granularity).
func (s *Service) peakUsage30d(ctx context.Context, projectID string, now time.Time) (int64, int64, error) {
	since := now.AddDate(0, 0, -30)
	rows, err := s.db.QueryContext(ctx, `
		SELECT COALESCE(max(req), 0), COALESCE(max(tok), 0) FROM (
			SELECT bucket_start, sum(requests) AS req, sum(total_tokens) AS tok
			FROM usage_aggregates
			WHERE project_id = $1 AND granularity = 'day' AND bucket_start >= $2
			GROUP BY bucket_start
		) d`, projectID, since)
	if err != nil {
		return 0, 0, fmt.Errorf("ops quota peaks: %w", err)
	}
	defer rows.Close()
	var req, tok int64
	if rows.Next() {
		if err := rows.Scan(&req, &tok); err != nil {
			return 0, 0, err
		}
	}
	return req, tok, rows.Err()
}

// PatchProjectQuota updates a project's quota under optimistic locking on
// projects.version (ops-console §4.5, quota-and-rate-limit §7):
//
//   - the four dimensions are validated (positive ints, non-negative monthly
//     quota);
//   - a stale project_version is 409 conflict;
//   - the quotas row is created/updated, projects.version increments, and
//     quota.updated is dual-written to ops_audit_events and the tenant
//     audit_events (actor=ops_admin:<opu_id>) in the same transaction;
//   - after commit the per-project quota cache key is deleted and
//     catalog:version is incremented (ADR-0012) so the change is effective
//     immediately; reducing a quota never interrupts in-flight requests.
func (s *Service) PatchProjectQuota(ctx context.Context, actor Actor, in PatchQuotaInput) (*Quota, error) {
	if in.RPM <= 0 {
		return nil, apperror.ValidationFailed("rpm", "rpm must be greater than 0")
	}
	if in.TPM <= 0 {
		return nil, apperror.ValidationFailed("tpm", "tpm must be greater than 0")
	}
	if in.Concurrency <= 0 {
		return nil, apperror.ValidationFailed("concurrency", "concurrency must be greater than 0")
	}
	if in.MonthlyTokenQuota < 0 {
		return nil, apperror.ValidationFailed("monthly_token_quota", "monthly_token_quota must be greater than or equal to 0")
	}
	if in.ProjectVersion <= 0 {
		return nil, apperror.ValidationFailed("project_version", "project_version is required")
	}

	now := s.clk.Now()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("ops patch quota: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var orgID string
	var version int64
	var deletedAt sql.NullTime
	err = tx.QueryRowContext(ctx, `SELECT org_id, version, deleted_at FROM projects WHERE id = $1 FOR UPDATE`, in.ProjectID).
		Scan(&orgID, &version, &deletedAt)
	if errors.Is(err, sql.ErrNoRows) || deletedAt.Valid {
		return nil, apperror.NotFound()
	}
	if err != nil {
		return nil, fmt.Errorf("ops patch quota: load project: %w", err)
	}
	if version != in.ProjectVersion {
		return nil, apperror.Conflict("The project has been modified by another request.")
	}

	before := &Quota{
		RPM:               DefaultRPM,
		TPM:               DefaultTPM,
		Concurrency:       DefaultConcurrency,
		MonthlyTokenQuota: DefaultMonthlyTokenQuota,
	}
	if err := tx.QueryRowContext(ctx, `SELECT rpm, tpm, concurrency, monthly_token_quota FROM quotas WHERE project_id = $1`, in.ProjectID).
		Scan(&before.RPM, &before.TPM, &before.Concurrency, &before.MonthlyTokenQuota); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("ops patch quota: load quotas: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `INSERT INTO quotas (org_id, project_id, rpm, tpm, concurrency, monthly_token_quota, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (project_id) DO UPDATE SET
			rpm = EXCLUDED.rpm, tpm = EXCLUDED.tpm, concurrency = EXCLUDED.concurrency,
			monthly_token_quota = EXCLUDED.monthly_token_quota, updated_at = EXCLUDED.updated_at`,
		orgID, in.ProjectID, in.RPM, in.TPM, in.Concurrency, in.MonthlyTokenQuota, now); err != nil {
		return nil, fmt.Errorf("ops patch quota: upsert quotas: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE projects SET version = version + 1, updated_at = $1 WHERE id = $2`, now, in.ProjectID); err != nil {
		return nil, fmt.Errorf("ops patch quota: bump project version: %w", err)
	}

	scope, serr := tenant.NewScope(orgID)
	if serr != nil {
		return nil, serr
	}
	if err := s.audit.WriteTenantAndOpsTx(ctx, tx, scope, audit.Event{
		Actor: actor.dualActor(), Action: "quota.updated", TargetType: "project", TargetID: in.ProjectID,
		Before: map[string]any{
			"rpm": before.RPM, "tpm": before.TPM, "concurrency": before.Concurrency, "monthly_token_quota": before.MonthlyTokenQuota,
		},
		After: map[string]any{
			"rpm": in.RPM, "tpm": in.TPM, "concurrency": in.Concurrency, "monthly_token_quota": in.MonthlyTokenQuota,
		},
		IP: actor.IP, UserAgent: actor.UserAgent, CreatedAt: now,
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("ops patch quota: commit: %w", err)
	}

	// Effective immediately: invalidate the per-project quota cache and bump
	// the gateway snapshot version (ADR-0012).
	s.invalidateQuotaCache(ctx, in.ProjectID)
	s.bumpCatalogVersion(ctx)

	out, err := s.GetProjectQuota(ctx, in.ProjectID)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Service) invalidateQuotaCache(ctx context.Context, projectID string) {
	if s.rds == nil {
		return
	}
	if _, err := s.rds.DelCtx(ctx, QuotaCacheKeyPrefix+projectID); err != nil {
		logx.WithContext(ctx).Errorf("ops: delete quota cache: %v", err)
	}
}
