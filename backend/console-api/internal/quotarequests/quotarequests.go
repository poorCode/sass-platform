// Package quotarequests implements the Quota Request lifecycle
// (GLOSSARY.md Quota Request; ADR-0023; docs/api/console-api.md §2.10, §2.11,
// §3, §9; docs/data/quota-and-rate-limit.md §1).
//
// A member whose Personal Quota is not enough submits a Quota Request
// (requested_pt_micro > 0, reason 1..500 chars, status pending) for their own
// Membership; at most one pending request exists per member (partial unique
// index quota_requests_one_pending_idx). Every active role (including Viewer)
// may create, list and cancel their own requests; Owner/Admin review the
// Organization's requests and may approve (which sets the member's
// personal_quotas.monthly_pt_micro to the requested value in the same
// transaction and invalidates the gateway quota config cache after commit) or
// reject (optional note; quota unchanged). Nobody can approve or reject their
// own request (403 forbidden). Cross-org and other members' request ids are
// 404 not_found (no existence leak).
//
// Every write audits quota_request.{create,cancel,approve,reject} in the same
// transaction with before/after whitelisted to amounts, status, source and the
// (length-capped) reason/note.
package quotarequests

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/poorCode/sass-platform/backend/console-api/internal/access"
	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/personalquota"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/audit"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/pagination"
	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
	"github.com/poorCode/sass-platform/backend/internal/tenant"
	"github.com/zeromicro/go-zero/core/logx"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

const (
	// StatusPending, StatusApproved, StatusRejected and StatusCancelled are
	// the quota_requests.status values.
	StatusPending   = "pending"
	StatusApproved  = "approved"
	StatusRejected  = "rejected"
	StatusCancelled = "cancelled"
	// StatusAll is the GET /quota-requests filter value matching every status.
	StatusAll = "all"

	// MaxReasonRunes is the inclusive maximum length of reason (500 chars).
	MaxReasonRunes = 500
	// MaxNoteRunes is the inclusive maximum length of the reject decision note.
	MaxNoteRunes = 500

	// TargetTypeQuotaRequest is the audit target_type for quota request events.
	TargetTypeQuotaRequest = "quota_request"

	// ActionCreate, ActionCancel, ActionApprove and ActionReject are the tenant
	// audit actions.
	ActionCreate  = "quota_request.create"
	ActionCancel  = "quota_request.cancel"
	ActionApprove = "quota_request.approve"
	ActionReject  = "quota_request.reject"
)

// Request is a Quota Request view (the member's own list/create/cancel
// responses).
type Request struct {
	RequestID        string
	RequestedPTMicro int64
	Reason           string
	Status           string
	DecisionNote     *string
	DecidedBy        *string
	DecidedAt        *time.Time
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// AdminRequest is a Quota Request with the applicant's identity for the
// Owner/Admin list and approve/reject responses.
type AdminRequest struct {
	Request
	UserID string
	Email  string
}

// PendingSummary is the pending Quota Request summary embedded in GET
// /members for Owner/Admin callers.
type PendingSummary struct {
	RequestID        string
	RequestedPTMicro int64
	CreatedAt        time.Time
}

// RequestPage is one cursor-paginated page of a member's own requests.
type RequestPage struct {
	Items      []Request
	NextCursor *string
}

// AdminPage is one cursor-paginated page of the Organization's requests.
type AdminPage struct {
	Items      []AdminRequest
	NextCursor *string
}

// Config configures the Service.
type Config struct {
	// DefaultPersonalQuotaMicro is the platform default personal quota in
	// micro-pt (200 pt when non-positive) used to resolve the "before" quota
	// on approval.
	DefaultPersonalQuotaMicro int64
	// NewID is the injectable ID generator (defaults to ids.Real).
	NewID ids.Generator
}

// Input is the create/list input shared by the member endpoints.
type Input struct {
	RequestedPTMicro int64
	Reason           string
	IP               string
	UserAgent        string
}

// ListInput is the input of ListMine.
type ListInput struct {
	Limit  int
	Cursor string
}

// AdminListInput is the input of ListAdmin.
type AdminListInput struct {
	Status string
	Limit  int
	Cursor string
}

// DecideInput is the input of Cancel, Approve and Reject.
type DecideInput struct {
	RequestID string
	Note      string
	IP        string
	UserAgent string
}

// Service implements the Quota Request use cases.
type Service struct {
	db           *sql.DB
	rds          *redis.Redis
	clk          clock.Clock
	audit        *audit.Writer
	defaultMicro int64
	newID        ids.Generator
}

// NewService creates the Quota Request Service. rds may be nil (quota config
// cache invalidation on approve becomes a no-op).
func NewService(db *sql.DB, rds *redis.Redis, clk clock.Clock, cfg Config) *Service {
	if clk == nil {
		clk = clock.System{}
	}
	def := cfg.DefaultPersonalQuotaMicro
	if def <= 0 {
		def = ratelimit.DefaultPersonalQuotaMicro
	}
	gen := cfg.NewID
	if gen == nil {
		gen = ids.Real
	}
	return &Service{
		db: db, rds: rds, clk: clk, audit: audit.NewWriterWithNow(db, clk.Now),
		defaultMicro: def, newID: gen,
	}
}

// cleanReason trims reason and validates 1..MaxReasonRunes characters.
func cleanReason(reason string) (string, error) {
	trimmed := strings.TrimSpace(reason)
	if trimmed == "" {
		return "", apperror.ValidationFailed("reason", "reason is required")
	}
	if utf8.RuneCountInString(trimmed) > MaxReasonRunes {
		return "", apperror.ValidationFailed("reason", fmt.Sprintf("reason must be at most %d characters", MaxReasonRunes))
	}
	return trimmed, nil
}

// cleanNote trims the optional reject note; empty means no note (nil), and a
// note longer than MaxNoteRunes runes is 400 validation_failed param note.
func cleanNote(note string) (*string, error) {
	trimmed := strings.TrimSpace(note)
	if trimmed == "" {
		return nil, nil
	}
	if utf8.RuneCountInString(trimmed) > MaxNoteRunes {
		return nil, apperror.ValidationFailed("note", fmt.Sprintf("note must be at most %d characters", MaxNoteRunes))
	}
	return &trimmed, nil
}

// scanRequest scans the common quota_requests columns (in Request field order).
func scanRequest(scanner interface{ Scan(...any) error }, r *Request) error {
	var note, decidedBy sql.NullString
	var decidedAt sql.NullTime
	if err := scanner.Scan(
		&r.RequestID, &r.RequestedPTMicro, &r.Reason, &r.Status,
		&note, &decidedBy, &decidedAt, &r.CreatedAt, &r.UpdatedAt,
	); err != nil {
		return err
	}
	if note.Valid {
		v := note.String
		r.DecisionNote = &v
	}
	if decidedBy.Valid {
		v := decidedBy.String
		r.DecidedBy = &v
	}
	if decidedAt.Valid {
		t := decidedAt.Time
		r.DecidedAt = &t
	}
	return nil
}

// requestColumns is the SELECT column list in scanRequest order.
const requestColumns = `request_id, requested_pt_micro, reason, status,
	decision_note, decided_by, decided_at, created_at, updated_at`

// Create submits a Quota Request for the session user (POST
// /personal/quota-requests; any active role, own request only):
//   - requested_pt_micro must be > 0 (else 400 validation_failed);
//   - reason is trimmed and must be 1..500 characters (else 400
//     validation_failed param reason);
//   - an existing pending request -> 409 conflict (also enforced by the
//     partial unique index; a 23505 is mapped to 409);
//   - inserts the qtr_ + ULID row and audits quota_request.create in the same
//     transaction.
func (s *Service) Create(ctx context.Context, sess *auth.Session, in Input) (*Request, error) {
	if _, _, err := access.RequirePermission(ctx, s.db, sess, rbac.SelfManage); err != nil {
		return nil, err
	}
	if in.RequestedPTMicro <= 0 {
		return nil, apperror.ValidationFailed("requested_pt_micro", "requested_pt_micro must be greater than 0")
	}
	reason, err := cleanReason(in.Reason)
	if err != nil {
		return nil, err
	}
	scope, err := access.ScopeFor(sess)
	if err != nil {
		return nil, err
	}
	now := s.clk.Now()
	requestID := s.newID("qtr_")

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("quotarequests: create begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	scoped := tenant.NewScoped(tx, scope)
	if _, err := scoped.Exec(ctx, `
		INSERT INTO quota_requests
			(org_id, request_id, user_id, requested_pt_micro, reason, status, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, 'pending', $6, $6)`,
		requestID, sess.UserID, in.RequestedPTMicro, reason, now); err != nil {
		if isUniqueViolation(err) {
			return nil, apperror.Conflict("You already have a pending quota request.")
		}
		return nil, fmt.Errorf("quotarequests: create insert: %w", err)
	}
	if err := s.audit.WriteTenantTx(ctx, tx, scope, audit.Event{
		Actor: sess.UserID, Action: ActionCreate,
		TargetType: TargetTypeQuotaRequest, TargetID: requestID,
		After: map[string]any{
			"requested_pt_micro": in.RequestedPTMicro, "status": StatusPending, "reason": reason,
		},
		IP: in.IP, UserAgent: in.UserAgent,
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("quotarequests: create commit: %w", err)
	}
	return &Request{
		RequestID: requestID, RequestedPTMicro: in.RequestedPTMicro, Reason: reason,
		Status: StatusPending, CreatedAt: now, UpdatedAt: now,
	}, nil
}

// ListMine returns the session user's own Quota Requests (GET
// /personal/quota-requests; any active role, own rows only), all statuses,
// ordered created_at DESC, request_id DESC, cursor-paginated.
func (s *Service) ListMine(ctx context.Context, sess *auth.Session, in ListInput) (*RequestPage, error) {
	if _, _, err := access.RequirePermission(ctx, s.db, sess, rbac.Read); err != nil {
		return nil, err
	}
	limit, err := pagination.CheckLimit(in.Limit)
	if err != nil {
		return nil, err
	}
	var cursorCreated time.Time
	var cursorID string
	if in.Cursor != "" {
		raw, derr := pagination.DecodeCursor(in.Cursor)
		if derr != nil {
			return nil, pagination.CursorError()
		}
		cursorCreated, cursorID, derr = pagination.DecodeTimeIDCursorRaw(raw)
		if derr != nil {
			return nil, pagination.CursorError()
		}
	}
	scope, err := access.ScopeFor(sess)
	if err != nil {
		return nil, err
	}
	rows, err := tenant.NewScoped(s.db, scope).Query(ctx, `
		SELECT `+requestColumns+`
		FROM quota_requests
		WHERE org_id = $1 AND user_id = $2
		  AND ($3::timestamptz IS NULL OR (created_at, request_id) < ($3, $4))
		ORDER BY created_at DESC, request_id DESC
		LIMIT $5`,
		sess.UserID, nullableTime(cursorCreated), cursorID, limit+1)
	if err != nil {
		return nil, fmt.Errorf("quotarequests: list mine: %w", err)
	}
	defer rows.Close()
	items := make([]Request, 0, limit)
	for rows.Next() {
		var r Request
		if err := scanRequest(rows, &r); err != nil {
			return nil, fmt.Errorf("quotarequests: scan mine: %w", err)
		}
		items = append(items, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("quotarequests: list mine rows: %w", err)
	}
	var next *string
	if len(items) > limit {
		items = items[:limit]
		c := pagination.EncodeCursor(pagination.EncodeTimeIDCursor(items[len(items)-1].CreatedAt, items[len(items)-1].RequestID))
		next = &c
	}
	return &RequestPage{Items: items, NextCursor: next}, nil
}

// Cancel cancels the session user's own pending Quota Request (POST
// /personal/quota-requests/:id/cancel; any active role):
//   - another user's, cross-org or unknown id -> 404 not_found;
//   - non-pending -> 409 conflict;
//   - sets status=cancelled, decided_by=caller, decided_at=now, updated_at=now
//     and audits quota_request.cancel in the same transaction.
func (s *Service) Cancel(ctx context.Context, sess *auth.Session, in DecideInput) (*Request, error) {
	if _, _, err := access.RequirePermission(ctx, s.db, sess, rbac.SelfManage); err != nil {
		return nil, err
	}
	scope, err := access.ScopeFor(sess)
	if err != nil {
		return nil, err
	}
	now := s.clk.Now()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("quotarequests: cancel begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	scoped := tenant.NewScoped(tx, scope)

	var r Request
	err = scanRequest(scoped.QueryRow(ctx, `
		SELECT `+requestColumns+`
		FROM quota_requests
		WHERE org_id = $1 AND request_id = $2 AND user_id = $3
		FOR UPDATE`, in.RequestID, sess.UserID), &r)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NotFound()
	}
	if err != nil {
		return nil, fmt.Errorf("quotarequests: cancel lock: %w", err)
	}
	if r.Status != StatusPending {
		return nil, apperror.Conflict("Only pending quota requests can be cancelled.")
	}
	if _, err := scoped.Exec(ctx, `
		UPDATE quota_requests
		SET status = 'cancelled', decided_by = $2, decided_at = $3, updated_at = $3
		WHERE org_id = $1 AND request_id = $4`,
		sess.UserID, now, r.RequestID); err != nil {
		return nil, fmt.Errorf("quotarequests: cancel update: %w", err)
	}
	decidedBy := sess.UserID
	if err := s.audit.WriteTenantTx(ctx, tx, scope, audit.Event{
		Actor: sess.UserID, Action: ActionCancel,
		TargetType: TargetTypeQuotaRequest, TargetID: r.RequestID,
		Before: map[string]any{"requested_pt_micro": r.RequestedPTMicro, "status": r.Status, "reason": r.Reason},
		After:  map[string]any{"requested_pt_micro": r.RequestedPTMicro, "status": StatusCancelled, "reason": r.Reason},
		IP:     in.IP, UserAgent: in.UserAgent,
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("quotarequests: cancel commit: %w", err)
	}
	r.Status = StatusCancelled
	r.DecidedBy = &decidedBy
	r.DecidedAt = &now
	r.UpdatedAt = now
	return &r, nil
}

// parseStatusFilter validates the Owner/Admin status filter: "" defaults to
// pending; pending / approved / rejected / cancelled / all are accepted.
func parseStatusFilter(raw string) (*string, error) {
	status := strings.TrimSpace(raw)
	if status == "" {
		status = StatusPending
	}
	switch status {
	case StatusPending, StatusApproved, StatusRejected, StatusCancelled:
		return &status, nil
	case StatusAll:
		return nil, nil
	default:
		return nil, apperror.ValidationFailed("status", "status must be one of pending, approved, rejected, cancelled, all")
	}
}

// ListAdmin returns the Organization's Quota Requests for Owner/Admin callers
// (GET /quota-requests): status filter (default pending; all), created_at
// DESC cursor pagination, each item carrying the applicant's user_id and
// email.
func (s *Service) ListAdmin(ctx context.Context, sess *auth.Session, in AdminListInput) (*AdminPage, error) {
	if _, _, err := access.RequirePermission(ctx, s.db, sess, rbac.MemberManage); err != nil {
		return nil, err
	}
	status, err := parseStatusFilter(in.Status)
	if err != nil {
		return nil, err
	}
	limit, err := pagination.CheckLimit(in.Limit)
	if err != nil {
		return nil, err
	}
	var cursorCreated time.Time
	var cursorID string
	if in.Cursor != "" {
		raw, derr := pagination.DecodeCursor(in.Cursor)
		if derr != nil {
			return nil, pagination.CursorError()
		}
		cursorCreated, cursorID, derr = pagination.DecodeTimeIDCursorRaw(raw)
		if derr != nil {
			return nil, pagination.CursorError()
		}
	}
	scope, err := access.ScopeFor(sess)
	if err != nil {
		return nil, err
	}
	rows, err := tenant.NewScoped(s.db, scope).Query(ctx, `
		SELECT q.request_id, q.requested_pt_micro, q.reason, q.status,
		       q.decision_note, q.decided_by, q.decided_at, q.created_at, q.updated_at,
		       q.user_id, u.email
		FROM quota_requests q
		JOIN users u ON u.user_id = q.user_id
		WHERE q.org_id = $1
		  AND ($2::text IS NULL OR q.status = $2)
		  AND ($3::timestamptz IS NULL OR (q.created_at, q.request_id) < ($3, $4))
		ORDER BY q.created_at DESC, q.request_id DESC
		LIMIT $5`,
		status, nullableTime(cursorCreated), cursorID, limit+1)
	if err != nil {
		return nil, fmt.Errorf("quotarequests: list admin: %w", err)
	}
	defer rows.Close()
	items := make([]AdminRequest, 0, limit)
	for rows.Next() {
		var it AdminRequest
		var note, decidedBy sql.NullString
		var decidedAt sql.NullTime
		if err := rows.Scan(
			&it.RequestID, &it.RequestedPTMicro, &it.Reason, &it.Status,
			&note, &decidedBy, &decidedAt, &it.CreatedAt, &it.UpdatedAt,
			&it.UserID, &it.Email,
		); err != nil {
			return nil, fmt.Errorf("quotarequests: scan admin: %w", err)
		}
		if note.Valid {
			v := note.String
			it.DecisionNote = &v
		}
		if decidedBy.Valid {
			v := decidedBy.String
			it.DecidedBy = &v
		}
		if decidedAt.Valid {
			t := decidedAt.Time
			it.DecidedAt = &t
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("quotarequests: list admin rows: %w", err)
	}
	var next *string
	if len(items) > limit {
		items = items[:limit]
		c := pagination.EncodeCursor(pagination.EncodeTimeIDCursor(items[len(items)-1].CreatedAt, items[len(items)-1].RequestID))
		next = &c
	}
	return &AdminPage{Items: items, NextCursor: next}, nil
}

// lockRequest loads and locks the request plus its applicant user_id inside
// tx; cross-org / missing is 404 not_found and deciding one's own request is
// 403 forbidden (checked before the status snapshot).
func lockRequest(ctx context.Context, tx *sql.Tx, scope tenant.Scope, sess *auth.Session, requestID string) (*Request, string, error) {
	var r Request
	var userID string
	var note, decidedBy sql.NullString
	var decidedAt sql.NullTime
	err := tenant.NewScoped(tx, scope).QueryRow(ctx, `
		SELECT q.request_id, q.requested_pt_micro, q.reason, q.status,
		       q.decision_note, q.decided_by, q.decided_at, q.created_at, q.updated_at,
		       q.user_id
		FROM quota_requests q
		WHERE q.org_id = $1 AND q.request_id = $2
		FOR UPDATE OF q`, requestID).Scan(
		&r.RequestID, &r.RequestedPTMicro, &r.Reason, &r.Status,
		&note, &decidedBy, &decidedAt, &r.CreatedAt, &r.UpdatedAt, &userID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", apperror.NotFound()
	}
	if err != nil {
		return nil, "", fmt.Errorf("quotarequests: lock request: %w", err)
	}
	if note.Valid {
		v := note.String
		r.DecisionNote = &v
	}
	if decidedBy.Valid {
		v := decidedBy.String
		r.DecidedBy = &v
	}
	if decidedAt.Valid {
		t := decidedAt.Time
		r.DecidedAt = &t
	}
	if userID == sess.UserID {
		return nil, "", apperror.Forbidden()
	}
	return &r, userID, nil
}

// Approve approves a pending Quota Request (POST /quota-requests/:id/approve;
// Owner/Admin only):
//   - cross-org / missing -> 404 not_found; own request -> 403 forbidden;
//     non-pending -> 409 conflict;
//   - in one transaction: upsert personal_quotas.monthly_pt_micro =
//     requested_pt_micro (updated_by = caller), mark the request approved
//     (decided_by/decided_at/updated_at = now), and write
//     quota_request.approve with before {monthly_pt_micro, source,
//     requested_pt_micro, status, reason} (the member's previous effective
//     quota) and after {monthly_pt_micro, source: "set", requested_pt_micro,
//     status: "approved", reason};
//   - after commit: delete the member's personal quota config cache key
//     quota:personal:cfg:<org_id>:<user_id> so the new quota takes effect
//     immediately.
func (s *Service) Approve(ctx context.Context, sess *auth.Session, in DecideInput) (*AdminRequest, error) {
	if _, _, err := access.RequirePermission(ctx, s.db, sess, rbac.MemberManage); err != nil {
		return nil, err
	}
	scope, err := access.ScopeFor(sess)
	if err != nil {
		return nil, err
	}
	now := s.clk.Now()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("quotarequests: approve begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	r, userID, err := lockRequest(ctx, tx, scope, sess, in.RequestID)
	if err != nil {
		return nil, err
	}
	if r.Status != StatusPending {
		return nil, apperror.Conflict("Only pending quota requests can be approved.")
	}
	beforeMonthly, beforeSource, err := personalquota.Resolve(ctx, tx, scope, userID, s.defaultMicro)
	if err != nil {
		return nil, err
	}
	scoped := tenant.NewScoped(tx, scope)
	if _, err := scoped.Exec(ctx, `
		INSERT INTO personal_quotas (org_id, user_id, monthly_pt_micro, updated_by, updated_at)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (org_id, user_id) DO UPDATE SET
			monthly_pt_micro = EXCLUDED.monthly_pt_micro,
			updated_by = EXCLUDED.updated_by,
			updated_at = EXCLUDED.updated_at`,
		userID, r.RequestedPTMicro, sess.UserID, now); err != nil {
		return nil, fmt.Errorf("quotarequests: approve upsert quota: %w", err)
	}
	if _, err := scoped.Exec(ctx, `
		UPDATE quota_requests
		SET status = 'approved', decided_by = $2, decided_at = $3, updated_at = $3
		WHERE org_id = $1 AND request_id = $4`,
		sess.UserID, now, r.RequestID); err != nil {
		return nil, fmt.Errorf("quotarequests: approve update: %w", err)
	}
	if err := s.audit.WriteTenantTx(ctx, tx, scope, audit.Event{
		Actor: sess.UserID, Action: ActionApprove,
		TargetType: TargetTypeQuotaRequest, TargetID: r.RequestID,
		Before: map[string]any{
			"monthly_pt_micro": beforeMonthly, "source": beforeSource,
			"requested_pt_micro": r.RequestedPTMicro, "status": r.Status, "reason": r.Reason,
		},
		After: map[string]any{
			"monthly_pt_micro": r.RequestedPTMicro, "source": personalquota.SourceSet,
			"requested_pt_micro": r.RequestedPTMicro, "status": StatusApproved, "reason": r.Reason,
		},
		IP: in.IP, UserAgent: in.UserAgent,
	}); err != nil {
		return nil, err
	}
	var email string
	if err := tx.QueryRowContext(ctx, `SELECT email FROM users WHERE user_id = $1`, userID).Scan(&email); err != nil {
		return nil, fmt.Errorf("quotarequests: approve load email: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("quotarequests: approve commit: %w", err)
	}
	// Effective immediately: evict the gateway's personal quota config cache
	// entry (the DB is authoritative; a stale entry would serve the old quota
	// until its short TTL expires).
	if err := ratelimit.InvalidatePersonalQuota(ctx, s.rds, sess.CurrentOrgID, userID); err != nil {
		logx.WithContext(ctx).Errorf("quotarequests: invalidate personal quota cache: %v", err)
	}
	decidedBy := sess.UserID
	r.Status = StatusApproved
	r.DecidedBy = &decidedBy
	r.DecidedAt = &now
	r.UpdatedAt = now
	return &AdminRequest{Request: *r, UserID: userID, Email: email}, nil
}

// Reject rejects a pending Quota Request (POST /quota-requests/:id/reject;
// Owner/Admin only):
//   - cross-org / missing -> 404 not_found; own request -> 403 forbidden;
//     non-pending -> 409 conflict; note > 500 chars -> 400 validation_failed
//     param note;
//   - sets status=rejected, decision_note (NULL when empty), decided_by,
//     decided_at, updated_at and audits quota_request.reject in the same
//     transaction; the member's Personal Quota is not changed.
func (s *Service) Reject(ctx context.Context, sess *auth.Session, in DecideInput) (*AdminRequest, error) {
	if _, _, err := access.RequirePermission(ctx, s.db, sess, rbac.MemberManage); err != nil {
		return nil, err
	}
	note, err := cleanNote(in.Note)
	if err != nil {
		return nil, err
	}
	scope, err := access.ScopeFor(sess)
	if err != nil {
		return nil, err
	}
	now := s.clk.Now()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("quotarequests: reject begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	r, userID, err := lockRequest(ctx, tx, scope, sess, in.RequestID)
	if err != nil {
		return nil, err
	}
	if r.Status != StatusPending {
		return nil, apperror.Conflict("Only pending quota requests can be rejected.")
	}
	var noteArg any
	if note != nil {
		noteArg = *note
	}
	scoped := tenant.NewScoped(tx, scope)
	if _, err := scoped.Exec(ctx, `
		UPDATE quota_requests
		SET status = 'rejected', decision_note = $2, decided_by = $3, decided_at = $4, updated_at = $4
		WHERE org_id = $1 AND request_id = $5`,
		noteArg, sess.UserID, now, r.RequestID); err != nil {
		return nil, fmt.Errorf("quotarequests: reject update: %w", err)
	}
	after := map[string]any{
		"requested_pt_micro": r.RequestedPTMicro, "status": StatusRejected, "reason": r.Reason,
	}
	if note != nil {
		after["note"] = *note
	}
	if err := s.audit.WriteTenantTx(ctx, tx, scope, audit.Event{
		Actor: sess.UserID, Action: ActionReject,
		TargetType: TargetTypeQuotaRequest, TargetID: r.RequestID,
		Before: map[string]any{"requested_pt_micro": r.RequestedPTMicro, "status": r.Status, "reason": r.Reason},
		After:  after,
		IP:     in.IP, UserAgent: in.UserAgent,
	}); err != nil {
		return nil, err
	}
	var email string
	if err := tx.QueryRowContext(ctx, `SELECT email FROM users WHERE user_id = $1`, userID).Scan(&email); err != nil {
		return nil, fmt.Errorf("quotarequests: reject load email: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("quotarequests: reject commit: %w", err)
	}
	decidedBy := sess.UserID
	r.Status = StatusRejected
	r.DecisionNote = note
	r.DecidedBy = &decidedBy
	r.DecidedAt = &now
	r.UpdatedAt = now
	return &AdminRequest{Request: *r, UserID: userID, Email: email}, nil
}

// PendingByUser returns, for each userID in the page, their pending Quota
// Request summary keyed by user_id (members without one are absent). It is a
// single batch query used by GET /members for Owner/Admin callers.
func PendingByUser(ctx context.Context, q tenant.Execer, scope tenant.Scope, userIDs []string) (map[string]PendingSummary, error) {
	out := make(map[string]PendingSummary, len(userIDs))
	if len(userIDs) == 0 {
		return out, nil
	}
	rows, err := tenant.NewScoped(q, scope).Query(ctx, `
		SELECT request_id, user_id, requested_pt_micro, created_at
		FROM quota_requests
		WHERE org_id = $1 AND user_id = ANY($2) AND status = 'pending'`, userIDs)
	if err != nil {
		return nil, fmt.Errorf("quotarequests: batch pending: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var p PendingSummary
		var userID string
		if err := rows.Scan(&p.RequestID, &userID, &p.RequestedPTMicro, &p.CreatedAt); err != nil {
			return nil, fmt.Errorf("quotarequests: scan batch pending: %w", err)
		}
		out[userID] = p
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("quotarequests: batch pending rows: %w", err)
	}
	return out, nil
}

func nullableTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}
