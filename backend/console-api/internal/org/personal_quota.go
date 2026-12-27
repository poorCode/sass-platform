package org

import (
	"context"
	"fmt"

	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/personalquota"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/audit"
	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
	"github.com/poorCode/sass-platform/backend/internal/tenant"
	"github.com/zeromicro/go-zero/core/logx"
)

// PatchPersonalQuotaInput is the input of PatchMemberPersonalQuota.
type PatchPersonalQuotaInput struct {
	MemberID       string
	MonthlyPTMicro int64
	IP             string
	UserAgent      string
}

// PatchMemberPersonalQuota sets a member's Personal Quota (PATCH
// /members/:id/personal-quota; docs/api/console-api.md §2.2, §3, §9; ADR-0023):
//   - Owner/Admin only (Developer/Viewer 403 forbidden; live role check);
//   - :id is the mem_id; the target must be an active membership of the
//     session's current org (cross-org, removed or missing -> 404 not_found);
//   - monthly_pt_micro is an integer >= 0 (0 = 禁止调用); invalid -> 400
//     validation_failed param monthly_pt_micro;
//   - in one transaction: upsert personal_quotas (updated_by = caller user id,
//     updated_at = now) and write the tenant audit personal_quota.update with
//     before {monthly_pt_micro, source} (the old effective quota) and after
//     {monthly_pt_micro, source: "set"}; lowering the quota does not interrupt
//     in-flight requests (the gateway reads the config on each new request);
//   - after commit: delete the personal quota config cache key
//     quota:personal:cfg:<org_id>:<user_id> so the change takes effect
//     immediately (gateway reads it in PQ-06);
//   - returns the updated member summary (same shape as GET /members items,
//     including personal_quota for the Owner/Admin caller).
func (s *Service) PatchMemberPersonalQuota(ctx context.Context, sess *auth.Session, in PatchPersonalQuotaInput) (*Member, error) {
	_, callerRole, err := s.requirePermission(ctx, sess, rbac.MemberManage)
	if err != nil {
		return nil, err
	}
	if in.MonthlyPTMicro < 0 {
		return nil, apperror.ValidationFailed("monthly_pt_micro", "monthly_pt_micro must be greater than or equal to 0")
	}
	scope, err := scopeFor(sess)
	if err != nil {
		return nil, err
	}
	now := s.clk.Now()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("org: patch personal quota begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	target, err := lockActiveMember(ctx, tx, scope, in.MemberID)
	if err != nil {
		return nil, err
	}
	if target == nil {
		return nil, apperror.NotFound()
	}
	beforeMonthly, beforeSource, err := personalquota.Resolve(ctx, tx, scope, target.UserID, s.personalQuota.DefaultMicro())
	if err != nil {
		return nil, err
	}
	if _, err := tenant.NewScoped(tx, scope).Exec(ctx, `
		INSERT INTO personal_quotas (org_id, user_id, monthly_pt_micro, updated_by, updated_at)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (org_id, user_id) DO UPDATE SET
			monthly_pt_micro = EXCLUDED.monthly_pt_micro,
			updated_by = EXCLUDED.updated_by,
			updated_at = EXCLUDED.updated_at`,
		target.UserID, in.MonthlyPTMicro, sess.UserID, now); err != nil {
		return nil, fmt.Errorf("org: patch personal quota upsert: %w", err)
	}
	if err := s.audit.WriteTenantTx(ctx, tx, scope, audit.Event{
		Actor: sess.UserID, Action: personalquota.ActionUpdate,
		TargetType: personalquota.TargetTypeMember, TargetID: in.MemberID,
		Before: map[string]any{"monthly_pt_micro": beforeMonthly, "source": beforeSource},
		After:  map[string]any{"monthly_pt_micro": in.MonthlyPTMicro, "source": personalquota.SourceSet},
		IP:     in.IP, UserAgent: in.UserAgent,
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("org: patch personal quota commit: %w", err)
	}
	// Effective immediately: evict the gateway's personal quota config cache
	// entry (the DB is authoritative; a stale entry would serve the old quota
	// until its short TTL expires).
	if err := ratelimit.InvalidatePersonalQuota(ctx, s.rds, sess.CurrentOrgID, target.UserID); err != nil {
		logx.WithContext(ctx).Errorf("org: invalidate personal quota cache: %v", err)
	}
	member := target.view(rbac.CanSeeLastLogin(callerRole))
	start, end := ratelimit.MonthBounds(now)
	used, err := personalquota.UsedPT(ctx, s.db, scope, target.UserID, start, end)
	if err != nil {
		return nil, err
	}
	if rbac.CanSeeLastLogin(callerRole) {
		member.PersonalQuota = &personalquota.MemberQuota{
			MonthlyPTMicro: in.MonthlyPTMicro,
			UsedPTMicro:    used,
			Source:         personalquota.SourceSet,
		}
	}
	return &member, nil
}
