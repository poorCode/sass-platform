// Package personalquota implements the Personal Quota read use case
// (GET /personal/quota, docs/api/console-api.md §2.10; ADR-0023;
// GLOSSARY.md Personal Quota / Quota Period; docs/data/quota-and-rate-limit.md
// §1) and the shared effective-quota / month-usage SQL helpers reused by the
// org service (GET /members personal_quota, PATCH /members/:id/personal-quota).
//
// Effective quota resolution: a personal_quotas row holds an admin-set quota
// (source "set"; an explicit 0 forbids calls), while a missing row inherits
// the platform default (source "default", 200 pt = 200_000_000 micro-pt unless
// configured otherwise). Used pt is the current UTC calendar month (Quota
// Period) sum of the append-only usage_costs pt ledger for the user; the
// period KPI (requests / tokens / pt / covered models) comes from
// usage_aggregates (day rows, user dimension) and usage_costs.
//
// All queries are tenant-scoped (ADR-0001) and always operate on the session
// user's own (org_id, user_id) — there is no user id parameter.
package personalquota

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/access"
	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
	"github.com/poorCode/sass-platform/backend/internal/tenant"
)

const (
	// SourceSet is the source of an admin-set personal_quotas row.
	SourceSet = "set"
	// SourceDefault is the source of a member without a personal_quotas row
	// (inherits the platform default quota).
	SourceDefault = "default"

	// ActionUpdate is the tenant audit action for PATCH
	// /members/:id/personal-quota (docs/operations/audit-and-privacy.md §1.3).
	ActionUpdate = "personal_quota.update"
	// TargetTypeMember is the audit target_type for personal quota updates.
	TargetTypeMember = "member"
)

// Config configures the Service.
type Config struct {
	// DefaultMonthlyPTMicro is the platform default personal quota in
	// micro-pt; non-positive falls back to 200 pt (ratelimit.DefaultPersonalQuotaMicro).
	DefaultMonthlyPTMicro int64
}

// MonthKPI is the current Quota Period's KPI for the session user.
type MonthKPI struct {
	Requests      int64
	TotalTokens   int64
	PTMicro       int64
	CoveredModels int64
}

// View is the GET /personal/quota response view.
type View struct {
	MonthlyPTMicro        int64
	UsedPTMicro           int64
	RemainingPTMicro      int64
	Source                string
	DefaultMonthlyPTMicro int64
	PeriodStart           time.Time
	PeriodEnd             time.Time
	Exhausted             bool
	Month                 MonthKPI
}

// MemberQuota is the per-member personal_quota view returned to Owner/Admin
// in GET /members and PATCH /members/:id/personal-quota.
type MemberQuota struct {
	MonthlyPTMicro int64
	UsedPTMicro    int64
	Source         string
}

// Service implements the personal quota read use case.
type Service struct {
	db           *sql.DB
	clk          clock.Clock
	defaultMicro int64
}

// NewService creates the personal quota Service. A zero/negative configured
// default falls back to 200 pt.
func NewService(db *sql.DB, clk clock.Clock, cfg Config) *Service {
	if clk == nil {
		clk = clock.System{}
	}
	def := cfg.DefaultMonthlyPTMicro
	if def <= 0 {
		def = ratelimit.DefaultPersonalQuotaMicro
	}
	return &Service{db: db, clk: clk, defaultMicro: def}
}

// DefaultMicro returns the effective platform default personal quota in
// micro-pt.
func (s *Service) DefaultMicro() int64 { return s.defaultMicro }

// Get returns the session user's effective Personal Quota for the current UTC
// calendar month (Quota Period), the used pt from the ledger, the remaining
// pt (may be negative when overspent), the source, period bounds and the
// month KPI. Any active role may read only their own quota.
func (s *Service) Get(ctx context.Context, sess *auth.Session) (*View, error) {
	if _, _, err := access.RequirePermission(ctx, s.db, sess, rbac.Read); err != nil {
		return nil, err
	}
	scope, err := access.ScopeFor(sess)
	if err != nil {
		return nil, err
	}
	start, end := ratelimit.MonthBounds(s.clk.Now())
	monthly, source, err := Resolve(ctx, s.db, scope, sess.UserID, s.defaultMicro)
	if err != nil {
		return nil, err
	}
	used, err := UsedPT(ctx, s.db, scope, sess.UserID, start, end)
	if err != nil {
		return nil, err
	}
	kpi, err := MonthKPIFor(ctx, s.db, scope, sess.UserID, start, end)
	if err != nil {
		return nil, err
	}
	kpi.PTMicro = used
	return &View{
		MonthlyPTMicro:        monthly,
		UsedPTMicro:           used,
		RemainingPTMicro:      monthly - used,
		Source:                source,
		DefaultMonthlyPTMicro: s.defaultMicro,
		PeriodStart:           start,
		PeriodEnd:             end,
		Exhausted:             used >= monthly,
		Month:                 kpi,
	}, nil
}

// Resolve returns the effective personal quota (micro-pt) and its source
// ("set" when a personal_quotas row exists, "default" when the member
// inherits the platform default) for userID in scope. q may be a *sql.DB or a
// *sql.Tx so callers can read the current row inside their transaction.
func Resolve(ctx context.Context, q tenant.Execer, scope tenant.Scope, userID string, defaultMicro int64) (monthly int64, source string, err error) {
	if defaultMicro <= 0 {
		defaultMicro = ratelimit.DefaultPersonalQuotaMicro
	}
	var v int64
	err = tenant.NewScoped(q, scope).QueryRow(ctx, `
		SELECT monthly_pt_micro FROM personal_quotas
		WHERE org_id = $1 AND user_id = $2`, userID).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return defaultMicro, SourceDefault, nil
	}
	if err != nil {
		return 0, "", fmt.Errorf("personalquota: resolve effective quota: %w", err)
	}
	return v, SourceSet, nil
}

// SetTx writes (upserts) the effective personal quota row for userID in scope
// inside the caller's transaction: monthly_pt_micro (0 = 禁止调用),
// updated_by and updated_at. It is the single write path for
// PATCH /members/:id/personal-quota and quota-request approval, so both keep
// the effective-quota semantics identical.
func SetTx(ctx context.Context, tx tenant.Execer, scope tenant.Scope, userID string, monthlyPTMicro int64, updatedBy string, now time.Time) error {
	if _, err := tenant.NewScoped(tx, scope).Exec(ctx, `
		INSERT INTO personal_quotas (org_id, user_id, monthly_pt_micro, updated_by, updated_at)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (org_id, user_id) DO UPDATE SET
			monthly_pt_micro = EXCLUDED.monthly_pt_micro,
			updated_by = EXCLUDED.updated_by,
			updated_at = EXCLUDED.updated_at`,
		userID, monthlyPTMicro, updatedBy, now.UTC()); err != nil {
		return fmt.Errorf("personalquota: set effective quota: %w", err)
	}
	return nil
}

// UsedPT returns the user's used pt (micro-pt) in the half-open [start, end)
// range summed from the append-only usage_costs pt ledger.
func UsedPT(ctx context.Context, q tenant.Execer, scope tenant.Scope, userID string, start, end time.Time) (int64, error) {
	var used int64
	err := tenant.NewScoped(q, scope).QueryRow(ctx, `
		SELECT coalesce(sum(pt_micro), 0)::bigint FROM usage_costs
		WHERE org_id = $1 AND user_id = $2 AND event_time >= $3 AND event_time < $4`,
		userID, start.UTC(), end.UTC()).Scan(&used)
	if err != nil {
		return 0, fmt.Errorf("personalquota: sum usage_costs: %w", err)
	}
	return used, nil
}

// MonthKPIFor returns the current Quota Period requests / total tokens /
// covered models for userID from usage_aggregates day buckets (the caller
// fills PTMicro from the ledger via UsedPT). CoveredModels counts the distinct
// models with activity in the period.
func MonthKPIFor(ctx context.Context, q tenant.Execer, scope tenant.Scope, userID string, start, end time.Time) (MonthKPI, error) {
	var kpi MonthKPI
	err := tenant.NewScoped(q, scope).QueryRow(ctx, `
		SELECT coalesce(sum(requests), 0)::bigint, coalesce(sum(total_tokens), 0)::bigint,
		       count(DISTINCT model_id)::bigint
		FROM usage_aggregates
		WHERE org_id = $1 AND user_id = $2 AND granularity = 'day'
		  AND bucket_start >= $3 AND bucket_start < $4`,
		userID, start.UTC(), end.UTC()).Scan(&kpi.Requests, &kpi.TotalTokens, &kpi.CoveredModels)
	if err != nil {
		return MonthKPI{}, fmt.Errorf("personalquota: month kpi: %w", err)
	}
	return kpi, nil
}

// BatchMemberQuotas resolves the personal_quota view (effective quota, used pt
// this month, source) for each userID of scope. It is used by GET /members for
// Owner/Admin callers: two batch queries (personal_quotas rows and usage_costs
// grouped by user_id) for the page's members.
func BatchMemberQuotas(ctx context.Context, q tenant.Execer, scope tenant.Scope, userIDs []string, defaultMicro int64, now time.Time) (map[string]MemberQuota, error) {
	if defaultMicro <= 0 {
		defaultMicro = ratelimit.DefaultPersonalQuotaMicro
	}
	out := make(map[string]MemberQuota, len(userIDs))
	if len(userIDs) == 0 {
		return out, nil
	}
	for _, id := range userIDs {
		out[id] = MemberQuota{MonthlyPTMicro: defaultMicro, Source: SourceDefault}
	}
	start, end := ratelimit.MonthBounds(now)
	scoped := tenant.NewScoped(q, scope)

	rows, err := scoped.Query(ctx, `
		SELECT user_id, monthly_pt_micro FROM personal_quotas
		WHERE org_id = $1 AND user_id = ANY($2)`, userIDs)
	if err != nil {
		return nil, fmt.Errorf("personalquota: batch quotas: %w", err)
	}
	for rows.Next() {
		var uid string
		var monthly int64
		if err := rows.Scan(&uid, &monthly); err != nil {
			rows.Close()
			return nil, fmt.Errorf("personalquota: scan batch quotas: %w", err)
		}
		if qv, ok := out[uid]; ok {
			qv.MonthlyPTMicro = monthly
			qv.Source = SourceSet
			out[uid] = qv
		}
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("personalquota: close batch quotas: %w", err)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("personalquota: batch quotas rows: %w", err)
	}

	usedRows, err := scoped.Query(ctx, `
		SELECT user_id, coalesce(sum(pt_micro), 0)::bigint FROM usage_costs
		WHERE org_id = $1 AND user_id = ANY($2) AND event_time >= $3 AND event_time < $4
		GROUP BY user_id`, userIDs, start.UTC(), end.UTC())
	if err != nil {
		return nil, fmt.Errorf("personalquota: batch used pt: %w", err)
	}
	for usedRows.Next() {
		var uid string
		var used int64
		if err := usedRows.Scan(&uid, &used); err != nil {
			usedRows.Close()
			return nil, fmt.Errorf("personalquota: scan batch used pt: %w", err)
		}
		if qv, ok := out[uid]; ok {
			qv.UsedPTMicro = used
			out[uid] = qv
		}
	}
	if err := usedRows.Close(); err != nil {
		return nil, fmt.Errorf("personalquota: close batch used pt: %w", err)
	}
	if err := usedRows.Err(); err != nil {
		return nil, fmt.Errorf("personalquota: batch used pt rows: %w", err)
	}
	return out, nil
}
