package org

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/access"
	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/personalquota"
	"github.com/poorCode/sass-platform/backend/console-api/internal/quotarequests"
	"github.com/poorCode/sass-platform/backend/internal/pagination"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
	"github.com/poorCode/sass-platform/backend/internal/sqllike"
	"github.com/poorCode/sass-platform/backend/internal/tenant"
)

// Member is one membership row joined with its user (GET /members,
// PATCH /members/:id). LastLoginAt, PersonalQuota and PendingQuotaRequest are
// only populated for Owner/Admin callers
// (docs/operations/audit-and-privacy.md §2; ADR-0023).
type Member struct {
	ID                  string
	UserID              string
	Email               string
	Role                string
	Status              string
	JoinedAt            time.Time
	LastLoginAt         *time.Time
	PersonalQuota       *personalquota.MemberQuota
	PendingQuotaRequest *quotarequests.PendingSummary
}

// ListMembersInput is the input of ListMembers.
type ListMembersInput struct {
	Q      string
	Limit  int
	Cursor string
}

// MemberPage is one cursor-paginated page of members.
type MemberPage struct {
	Items      []Member
	NextCursor *string
}

// ListMembers returns the active memberships of the session's current org,
// newest first (joined_at DESC, mem_id DESC), cursor-paginated
// (docs/api/console-api.md §4). last_login_at is included only for
// Owner/Admin callers (T-AUD-09). A non-empty Q matches the member email as
// a case-insensitive substring (ILIKE, wildcards escaped).
func (s *Service) ListMembers(ctx context.Context, sess *auth.Session, in ListMembersInput) (*MemberPage, error) {
	_, role, err := access.RequirePermission(ctx, s.db, sess, rbac.Read)
	if err != nil {
		return nil, err
	}
	limit, err := pagination.CheckLimit(in.Limit)
	if err != nil {
		return nil, err
	}
	var cursorJoined time.Time
	var cursorID string
	if in.Cursor != "" {
		raw, derr := pagination.DecodeCursor(in.Cursor)
		if derr != nil {
			return nil, pagination.CursorError()
		}
		cursorJoined, cursorID, derr = decodeMemberCursor(raw)
		if derr != nil {
			return nil, pagination.CursorError()
		}
	}
	var qPattern any
	if q := strings.TrimSpace(in.Q); q != "" {
		qPattern = sqllike.Contains(q)
	}
	scope, err := access.ScopeFor(sess)
	if err != nil {
		return nil, err
	}
	seeLastLogin := rbac.CanSeeLastLogin(role)

	// Unified query: the cursor predicate is applied when a cursor is present
	// (zero time + empty id means first page).
	scoped := tenant.NewScoped(s.db, scope)
	rows, err := scoped.Query(ctx, `
		SELECT m.mem_id, m.user_id, u.email, m.role, m.status, u.status, m.joined_at, u.last_login_at
		FROM memberships m
		JOIN users u ON u.user_id = m.user_id
		WHERE m.org_id = $1 AND m.status = 'active' AND m.deleted_at IS NULL
		  AND ($2::timestamptz IS NULL OR (m.joined_at, m.mem_id) < ($2, $3))
		  AND ($4::text IS NULL OR u.email ILIKE $4)
		ORDER BY m.joined_at DESC, m.mem_id DESC
		LIMIT $5`,
		nullableTime(cursorJoined), cursorID, qPattern, limit+1)
	if err != nil {
		return nil, fmt.Errorf("org: list members: %w", err)
	}
	defer rows.Close()
	items := make([]Member, 0, limit)
	for rows.Next() {
		var m Member
		var userStatus string
		var lastLogin sql.NullTime
		if err := rows.Scan(&m.ID, &m.UserID, &m.Email, &m.Role, &m.Status, &userStatus, &m.JoinedAt, &lastLogin); err != nil {
			return nil, fmt.Errorf("org: scan member: %w", err)
		}
		// A disabled user keeps the membership in the list (console-identity
		// §6); surface the disabled state as the member's status.
		if userStatus == "disabled" {
			m.Status = "disabled"
		}
		if seeLastLogin && lastLogin.Valid {
			t := lastLogin.Time
			m.LastLoginAt = &t
		}
		items = append(items, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("org: list members rows: %w", err)
	}
	if seeLastLogin && len(items) > 0 {
		// Owner/Admin also see each member's effective personal quota and
		// this month's used pt (batch: one query per table for the page).
		userIDs := make([]string, len(items))
		for i := range items {
			userIDs[i] = items[i].UserID
		}
		quotas, qerr := personalquota.BatchMemberQuotas(ctx, s.db, scope, userIDs, s.personalQuota.DefaultMicro(), s.clk.Now())
		if qerr != nil {
			return nil, qerr
		}
		for i := range items {
			if qv, ok := quotas[items[i].UserID]; ok {
				v := qv
				items[i].PersonalQuota = &v
			}
		}
		// Each member's currently pending Quota Request, if any (batch).
		pending, perr := quotarequests.PendingByUser(ctx, s.db, scope, userIDs)
		if perr != nil {
			return nil, perr
		}
		for i := range items {
			if pv, ok := pending[items[i].UserID]; ok {
				v := pv
				items[i].PendingQuotaRequest = &v
			}
		}
	}
	var next *string
	if len(items) > limit {
		items = items[:limit]
		c := pagination.EncodeCursor(encodeMemberCursor(items[len(items)-1]))
		next = &c
	}
	return &MemberPage{Items: items, NextCursor: next}, nil
}

// encodeMemberCursor encodes the pagination key (RFC3339Nano joined_at +
// "|" + mem_id). The key is returned by EncodeCursor as an opaque cursor.
func encodeMemberCursor(m Member) string {
	return encodeTimeIDCursor(m.JoinedAt, m.ID)
}

func decodeMemberCursor(raw string) (time.Time, string, error) {
	return decodeTimeIDCursor(raw)
}

func nullableTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t
}
