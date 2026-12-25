// Package quota implements the read-only project quota view
// (docs/api/console-api.md §2.5, §3; docs/data/quota-and-rate-limit.md §1):
// the project's effective quota (its quotas row or the platform default) plus
// the peak daily usage over the last 30 days from usage_aggregates.
//
// Quota changes are platform-internal operations (ops-api); the console is
// read-only. Cross-org project ids are 404 not_found (T-ISO-01).
package quota

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/poorCode/sass-platform/backend/console-api/internal/access"
	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
	"github.com/poorCode/sass-platform/backend/internal/tenant"
)

// Quota is the effective project quota plus the 30-day peak usage.
type Quota struct {
	RPM               int
	TPM               int64
	Concurrency       int
	MonthlyTokenQuota int64
	Peak30dRequests   int64
	Peak30dTokens     int64
}

// Service implements the quota read use case.
type Service struct {
	db  *sql.DB
	clk clock.Clock
}

// NewService creates the quota Service.
func NewService(db *sql.DB, clk clock.Clock) *Service {
	if clk == nil {
		clk = clock.System{}
	}
	return &Service{db: db, clk: clk}
}

// GetProjectQuota returns the effective quota for projectID in the session's
// current org and the peak daily requests/tokens over the last 30 days.
func (s *Service) GetProjectQuota(ctx context.Context, sess *auth.Session, projectID string) (*Quota, error) {
	if _, _, err := access.RequirePermission(ctx, s.db, sess, rbac.Read); err != nil {
		return nil, err
	}
	scope, err := access.ScopeFor(sess)
	if err != nil {
		return nil, err
	}
	scoped := tenant.NewScoped(s.db, scope)
	var one int
	err = scoped.QueryRow(ctx, `SELECT 1 FROM projects WHERE org_id = $1 AND id = $2 AND deleted_at IS NULL`, projectID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NotFound()
	}
	if err != nil {
		return nil, fmt.Errorf("quota: check project: %w", err)
	}

	q := ratelimit.DefaultQuota()
	var rpm int
	var tpm, monthly int64
	var conc int
	err = scoped.QueryRow(ctx, `SELECT rpm, tpm, concurrency, monthly_token_quota FROM quotas WHERE org_id = $1 AND project_id = $2`, projectID).
		Scan(&rpm, &tpm, &conc, &monthly)
	if err == nil {
		q = ratelimit.Quota{RPM: rpm, TPM: tpm, Concurrency: conc, MonthlyTokenQuota: monthly}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("quota: load quota: %w", err)
	}

	since := s.clk.Now().UTC().AddDate(0, 0, -30)
	rows, err := scoped.Query(ctx, `
		SELECT sum(requests), sum(total_tokens) FROM usage_aggregates
		WHERE org_id = $1 AND project_id = $2 AND granularity = 'day' AND bucket_start >= $3
		GROUP BY bucket_start`, projectID, since)
	if err != nil {
		return nil, fmt.Errorf("quota: peak usage: %w", err)
	}
	defer rows.Close()
	var peakReq, peakTok int64
	for rows.Next() {
		var req, tok int64
		if err := rows.Scan(&req, &tok); err != nil {
			return nil, fmt.Errorf("quota: scan peak: %w", err)
		}
		if req > peakReq {
			peakReq = req
		}
		if tok > peakTok {
			peakTok = tok
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("quota: peak rows: %w", err)
	}

	return &Quota{
		RPM: q.RPM, TPM: q.TPM, Concurrency: q.Concurrency, MonthlyTokenQuota: q.MonthlyTokenQuota,
		Peak30dRequests: peakReq, Peak30dTokens: peakTok,
	}, nil
}
