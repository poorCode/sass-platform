// Package audit implements the tenant audit event query
// (GET /console/api/audit-events, docs/api/console-api.md §2.8, §9;
// docs/operations/audit-and-privacy.md §1.2): Owner/Admin only (403 forbidden
// for Developer/Viewer), filters from/to/actor/action/target, cursor
// pagination newest first. `before`/`after` are returned as stored (already
// whitelisted and masked at write time); ip/user_agent are returned in full
// to Owner/Admin.
package audit

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/access"
	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/timeparams"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/pagination"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
	"github.com/poorCode/sass-platform/backend/internal/tenant"
)

// Event is one audit event row (GET /audit-events item).
type Event struct {
	EventID    string
	Actor      string
	Action     string
	TargetType string
	TargetID   string
	Before     map[string]any
	After      map[string]any
	IP         string
	UserAgent  string
	CreatedAt  time.Time
}

// ListInput is the input of ListEvents.
type ListInput struct {
	From   string
	To     string
	Actor  string
	Action string
	// Target filters by target: either "type:id" or a bare target id (the
	// type is then unconstrained).
	Target string
	Limit  int
	Cursor string
}

// EventPage is one cursor page of audit events.
type EventPage struct {
	Items      []Event
	NextCursor *string
}

// Service implements the audit query use case.
type Service struct {
	db *sql.DB
}

// NewService creates the audit Service.
func NewService(db *sql.DB) *Service { return &Service{db: db} }

// ListEvents returns the current org's audit events newest first
// (created_at DESC, event_id DESC). Owner/Admin only (AuditRead).
func (s *Service) ListEvents(ctx context.Context, sess *auth.Session, in ListInput) (*EventPage, error) {
	if _, _, err := access.RequirePermission(ctx, s.db, sess, rbac.AuditRead); err != nil {
		return nil, err
	}
	scope, err := access.ScopeFor(sess)
	if err != nil {
		return nil, err
	}
	limit := in.Limit
	if limit == 0 {
		limit = pagination.DefaultLimit
	}
	if limit < 1 || limit > pagination.MaxLimit {
		return nil, apperror.ValidationFailed("limit", fmt.Sprintf("limit must be between 1 and %d", pagination.MaxLimit))
	}
	var from, to *time.Time
	if in.From != "" {
		t, err := timeparams.ParseUTC("from", in.From)
		if err != nil {
			return nil, err
		}
		from = &t
	}
	if in.To != "" {
		t, err := timeparams.ParseUTC("to", in.To)
		if err != nil {
			return nil, err
		}
		to = &t
	}
	if from != nil && to != nil && !from.Before(*to) {
		return nil, apperror.ValidationFailed("from", "from must be before to")
	}
	var cursorCreated time.Time
	var cursorID string
	if in.Cursor != "" {
		raw, derr := pagination.DecodeCursor(in.Cursor)
		if derr != nil {
			return nil, apperror.ValidationFailed("cursor", "cursor is invalid")
		}
		cursorCreated, cursorID, derr = decodeTimeIDCursor(raw)
		if derr != nil {
			return nil, apperror.ValidationFailed("cursor", "cursor is invalid")
		}
	}
	var targetType, targetID string
	if in.Target != "" {
		if tt, tid, ok := strings.Cut(in.Target, ":"); ok && tt != "" && tid != "" {
			targetType, targetID = tt, tid
		} else {
			targetID = in.Target
		}
	}

	scoped := tenant.NewScoped(s.db, scope)
	rows, err := scoped.Query(ctx, `
		SELECT event_id, actor, action, target_type, target_id, before, after,
		       coalesce(ip, ''), coalesce(user_agent, ''), created_at
		FROM audit_events
		WHERE org_id = $1
		  AND ($2::timestamptz IS NULL OR created_at >= $2)
		  AND ($3::timestamptz IS NULL OR created_at < $3)
		  AND ($4 = '' OR actor = $4)
		  AND ($5 = '' OR action = $5)
		  AND ($6 = '' OR target_type = $6)
		  AND ($7 = '' OR target_id = $7)
		  AND ($8::timestamptz IS NULL OR (created_at, event_id) < ($8, $9))
		ORDER BY created_at DESC, event_id DESC
		LIMIT $10`,
		from, to, in.Actor, in.Action, targetType, targetID,
		nullableTime(cursorCreated), cursorID, limit+1)
	if err != nil {
		return nil, fmt.Errorf("audit: list events: %w", err)
	}
	defer rows.Close()
	items := make([]Event, 0, limit)
	for rows.Next() {
		var ev Event
		var before, after sql.NullString
		if err := rows.Scan(&ev.EventID, &ev.Actor, &ev.Action, &ev.TargetType, &ev.TargetID,
			&before, &after, &ev.IP, &ev.UserAgent, &ev.CreatedAt); err != nil {
			return nil, fmt.Errorf("audit: scan event: %w", err)
		}
		ev.Before = decodeMap(before)
		ev.After = decodeMap(after)
		items = append(items, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("audit: events rows: %w", err)
	}
	var next *string
	if len(items) > limit {
		items = items[:limit]
		c := pagination.EncodeCursor(encodeTimeIDCursor(items[len(items)-1].CreatedAt, items[len(items)-1].EventID))
		next = &c
	}
	return &EventPage{Items: items, NextCursor: next}, nil
}

func decodeMap(s sql.NullString) map[string]any {
	if !s.Valid || s.String == "" {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(s.String), &m); err != nil {
		return nil
	}
	return m
}

func nullableTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t
}

func encodeTimeIDCursor(t time.Time, id string) string {
	return t.UTC().Format(time.RFC3339Nano) + "|" + id
}

func decodeTimeIDCursor(raw string) (time.Time, string, error) {
	ts, id, ok := strings.Cut(raw, "|")
	if !ok || ts == "" || id == "" {
		return time.Time{}, "", fmt.Errorf("bad cursor")
	}
	t, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return time.Time{}, "", err
	}
	return t, id, nil
}
