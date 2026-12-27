// Package audit writes tenant audit_events and ops_audit_events rows and
// enforces the field whitelist and email masking of
// docs/operations/audit-and-privacy.md §1.
//
// Only whitelisted keys per action are stored in before/after (unknown keys are
// dropped, never written as null); email values are masked (`a***@example.com`);
// passwords, tokens, API keys and other secrets must never appear (they are not
// on any whitelist). Writes are append-only and, for business changes, run in
// the same transaction as the change (WriteTenantTx / WriteOpsTx) so a failed
// audit insert rolls the business change back (T-AUD-08).
package audit

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/poorCode/sass-platform/backend/internal/clientinfo"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/redact"
	"github.com/poorCode/sass-platform/backend/internal/tenant"
)

// Error is a validation error for an audit event.
type Error struct{ msg string }

func (e *Error) Error() string { return e.msg }

func errf(format string, args ...any) error {
	return &Error{msg: fmt.Sprintf(format, args...)}
}

// Event is one audit record. OrgID is required for tenant audit events
// (audit_events) and optional for ops events (ops_audit_events).
type Event struct {
	OrgID      string
	Actor      string
	Action     string
	TargetType string
	TargetID   string
	Before     map[string]any
	After      map[string]any
	IP         string
	UserAgent  string
	// CreatedAt is the event time; zero means time.Now().UTC().
	CreatedAt time.Time
}

// action keys whitelists (docs/operations/audit-and-privacy.md §1.3).
var (
	apiKeyKeys      = []string{"name", "status", "last4", "expires_at"}
	personalKeyKeys = []string{"last4", "status", "project_id"}
	memberKeys      = []string{"role", "status"}
	invitationKeys  = []string{"email", "role", "status", "expires_at"}
	projectKeys     = []string{"name", "status"}
	quotaKeys       = []string{"rpm", "tpm", "concurrency", "monthly_token_quota"}
	// personalQuotaKeys: before/after only the effective quota (micro-pt) and
	// its source (default | set) — never other members' data (audit-and-privacy §1.3).
	personalQuotaKeys = []string{"monthly_pt_micro", "source"}
	// quotaRequestMemberKeys: a Quota Request create/cancel (by the member) —
	// only the requested amount, status and reason (audit-and-privacy §1.3:
	// monthly_pt_micro/source/note are approve/reject-only). reason is
	// user-supplied text capped at 500 chars by the schema and truncated to
	// quotaRequestTextLimit when written.
	quotaRequestMemberKeys = []string{"requested_pt_micro", "status", "reason"}
	// quotaRequestDecideKeys: Quota Request approve/reject (by an Owner/Admin)
	// — the member keys plus the before/after effective quota
	// (monthly_pt_micro + source) and the optional decision note.
	quotaRequestDecideKeys = []string{
		"requested_pt_micro", "monthly_pt_micro", "source", "status", "reason", "note",
	}
	orgKeys   = []string{"name", "status"}
	userKeys  = []string{"status"}
	modelKeys = []string{
		"model_name", "provider", "router_model_id", "modalities",
		"context_window", "max_output_tokens", "status", "deprecated_at",
		"pt_multiplier_micro",
		"effective_from", "effective_to",
		"input_price", "output_price", "cache_read_price", "cache_write_price", "reasoning_price",
	}
	opsAdminKeys = []string{"email", "status"}
	privacyKeys  = []string{"user_id", "status"}
)

// allowedKeys maps every known action to its allowed before/after keys.
// Actions absent from the map get an empty payload (fail closed).
var allowedKeys = map[string][]string{
	"api_key.created":  apiKeyKeys,
	"api_key.rotated":  apiKeyKeys,
	"api_key.renamed":  apiKeyKeys,
	"api_key.disabled": apiKeyKeys,
	"api_key.enabled":  apiKeyKeys,
	"api_key.revoked":  apiKeyKeys,

	// Personal API Key events: before/after only last4/status/project_id; the
	// plaintext and hash are never written (ADR-0023, audit-and-privacy §1.3).
	"personal_api_key.create": personalKeyKeys,
	"personal_api_key.rotate": personalKeyKeys,

	"member.role_changed": memberKeys,
	"member.removed":      memberKeys,
	"member.left":         memberKeys,

	"invitation.created":  invitationKeys,
	"invitation.resent":   invitationKeys,
	"invitation.accepted": invitationKeys,
	"invitation.revoked":  invitationKeys,

	"project.created":    projectKeys,
	"project.renamed":    projectKeys,
	"project.archived":   projectKeys,
	"project.unarchived": projectKeys,
	"project.deleted":    projectKeys,

	"quota.updated":         quotaKeys,
	"personal_quota.update": personalQuotaKeys,

	// Quota Request lifecycle (GLOSSARY.md Quota Request, ADR-0023): create
	// and cancel by the member, approve/reject by an Owner/Admin (never their
	// own request). before/after only amounts, status, source, reason, note.
	"quota_request.create":  quotaRequestMemberKeys,
	"quota_request.cancel":  quotaRequestMemberKeys,
	"quota_request.approve": quotaRequestDecideKeys,
	"quota_request.reject":  quotaRequestDecideKeys,

	"org.created":   orgKeys,
	"org.renamed":   orgKeys,
	"org.suspended": orgKeys,
	"org.resumed":   orgKeys,

	"user.disabled":       userKeys,
	"user.enabled":        userKeys,
	"user.password_reset": userKeys,

	"model.created":        modelKeys,
	"model.updated":        modelKeys,
	"model.status_changed": modelKeys,
	"model.price_added":    modelKeys,

	"ops_admin.created":        opsAdminKeys,
	"ops_admin.disabled":       opsAdminKeys,
	"ops_admin.enabled":        opsAdminKeys,
	"ops_admin.password_reset": opsAdminKeys,

	// Actions with no before/after payload.
	"login.succeeded":      nil,
	"login.failed":         nil,
	"logout":               nil,
	"password.changed":     nil,
	"session.org_switched": nil,

	"privacy.deletion_request": privacyKeys,
}

// quotaRequestTextLimit caps the user-supplied free-text audit fields
// (reason / note) at 200 characters so the audit payload carries a summary
// rather than the full text while the quota_requests row keeps the original
// (≤ 500 chars; audit-and-privacy §1.3).
const quotaRequestTextLimit = 200

// truncateRunes returns s unchanged when it has at most limit runes, else the
// first limit runes followed by "…".
func truncateRunes(s string, limit int) string {
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n == limit {
			break
		}
		b.WriteRune(r)
		n++
	}
	b.WriteString("…")
	return b.String()
}

// Whitelist returns a copy of in containing only the keys allowed for action,
// with email values masked and quota-request free text (reason/note)
// length-capped. Unknown actions yield an empty map (nothing is stored). A nil
// input returns nil.
func Whitelist(action string, in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	keys, ok := allowedKeys[action]
	if !ok || len(keys) == 0 {
		return map[string]any{}
	}
	allowed := make(map[string]bool, len(keys))
	for _, k := range keys {
		allowed[k] = true
	}
	out := make(map[string]any, len(keys))
	for k, v := range in {
		if !allowed[k] {
			continue
		}
		// "不写 null 占位": whitelisted keys with no value are omitted rather
		// than stored as JSON null.
		if v == nil {
			continue
		}
		if k == "email" {
			if s, ok := v.(string); ok {
				out[k] = MaskEmail(s)
				continue
			}
		}
		if (k == "reason" || k == "note") && (action == "quota_request.create" ||
			action == "quota_request.cancel" || action == "quota_request.approve" ||
			action == "quota_request.reject") {
			if s, ok := v.(string); ok {
				out[k] = truncateRunes(s, quotaRequestTextLimit)
				continue
			}
		}
		out[k] = v
	}
	return out
}

// MaskEmail masks an email address to 首字符 + "***" + @domain, preserving
// surrounding whitespace and original case. The first character is a full
// UTF-8 rune. A value without "@" or with an empty local part is returned
// unchanged.
func MaskEmail(s string) string {
	at := strings.IndexByte(s, '@')
	if at <= 0 {
		return s
	}
	// Preserve leading whitespace.
	lead := len(s) - len(strings.TrimLeft(s, " \t"))
	if at <= lead {
		return s
	}
	_, size := utf8.DecodeRuneInString(s[lead:at])
	if size <= 0 {
		return s
	}
	return s[:lead+size] + "***" + s[at:]
}

// Writer inserts audit events.
type Writer struct {
	db  *sql.DB
	now func() time.Time
}

// NewWriter returns a Writer backed by db.
func NewWriter(db *sql.DB) *Writer { return &Writer{db: db} }

// NewWriterWithNow returns a Writer whose default CreatedAt (when an Event
// omits it) comes from now — typically a service's injected clock
// (docs/operations/testing-strategy.md §2.3: non-hot-path logic uses the
// injected Clock). nil falls back to time.Now.
func NewWriterWithNow(db *sql.DB, now func() time.Time) *Writer {
	if now == nil {
		now = time.Now
	}
	return &Writer{db: db, now: now}
}

// createdAt resolves the event time: Event.CreatedAt when set, otherwise the
// writer's clock (time.Now by default).
func (w *Writer) createdAt(ev Event) time.Time {
	if !ev.CreatedAt.IsZero() {
		return ev.CreatedAt
	}
	if w != nil && w.now != nil {
		return w.now().UTC()
	}
	return time.Now().UTC()
}

// validateTenantEvent checks the scope and event of a tenant audit write:
// the org comes from the tenant.Scope (ADR-0001); an Event.OrgID, when set,
// must match it (or never be used as the source of truth).
func validateEvent(ev Event) error {
	if strings.TrimSpace(ev.Action) == "" {
		return errf("audit: action is required")
	}
	if strings.TrimSpace(ev.Actor) == "" {
		return errf("audit: actor is required")
	}
	if strings.TrimSpace(ev.TargetType) == "" || strings.TrimSpace(ev.TargetID) == "" {
		return errf("audit: target_type and target_id are required")
	}
	return nil
}

func validateTenantEvent(scope tenant.Scope, ev Event) error {
	if strings.TrimSpace(scope.OrgID()) == "" {
		return tenant.ErrEmptyOrg
	}
	if ev.OrgID != "" && ev.OrgID != scope.OrgID() {
		return errf("audit: event org_id %q does not match tenant scope %q", ev.OrgID, scope.OrgID())
	}
	return validateEvent(ev)
}

func validateOpsEvent(ev Event) error { return validateEvent(ev) }

// marshalWhitelisted serializes the whitelisted before/after payload. nil
// maps become SQL NULL.
func marshalWhitelisted(action string, m map[string]any) (any, error) {
	wl := Whitelist(action, m)
	if wl == nil {
		return nil, nil
	}
	b, err := json.Marshal(wl)
	if err != nil {
		return nil, fmt.Errorf("audit: marshal payload: %w", err)
	}
	// Defense in depth: scrub the serialized payload in case a whitelisted
	// free-text field contains a credential pattern.
	scrubbed := redact.Scrub(string(b))
	if scrubbed != string(b) {
		// Re-validate that the scrubbed output is still JSON.
		if !json.Valid([]byte(scrubbed)) {
			scrubbed = fmt.Sprintf(`"%s"`, redact.Placeholder)
		}
	}
	return scrubbed, nil
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// execer is the transaction surface used by the writer to insert rows.
type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// prepared carries the payload shared by tenant and ops inserts.
type prepared struct {
	id        string
	before    any
	after     any
	createdAt time.Time
	ip        any
	userAgent any
}

func prepare(ev Event, prefix string, createdAt time.Time) (prepared, error) {
	before, err := marshalWhitelisted(ev.Action, ev.Before)
	if err != nil {
		return prepared{}, err
	}
	after, err := marshalWhitelisted(ev.Action, ev.After)
	if err != nil {
		return prepared{}, err
	}
	return prepared{
		id:        ids.Real(prefix),
		before:    before,
		after:     after,
		createdAt: createdAt,
		ip:        nullable(ev.IP),
		userAgent: nullable(clientinfo.TruncateUserAgent(ev.UserAgent)),
	}, nil
}

// WriteTenantTx inserts one audit_events row using tx (the caller's business
// transaction), so the audit write commits or rolls back with the change. The
// org_id is taken from the tenant scope and the insert goes through the
// tenant-scoped repository base, so the row can only be written for the
// caller's org (ADR-0001).
func (w *Writer) WriteTenantTx(ctx context.Context, tx *sql.Tx, scope tenant.Scope, ev Event) error {
	if err := validateTenantEvent(scope, ev); err != nil {
		return err
	}
	pr, err := prepare(ev, "aev_", w.createdAt(ev))
	if err != nil {
		return err
	}
	// Scoped prepends scope org_id as $1.
	scoped := tenant.NewScoped(tx, scope)
	_, err = scoped.Exec(ctx, `INSERT INTO audit_events
		(event_id, org_id, actor, action, target_type, target_id, before, after, ip, user_agent, created_at)
		VALUES ($2, $1, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
		pr.id, ev.Actor, ev.Action, ev.TargetType, ev.TargetID,
		pr.before, pr.after, pr.ip, pr.userAgent, pr.createdAt)
	if err != nil {
		return fmt.Errorf("audit: insert audit_events: %w", err)
	}
	return nil
}

// inTx runs fn inside its own transaction, rolling back on error.
func (w *Writer) inTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("audit: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// WriteTenant inserts one tenant audit event in its own transaction (for
// actions without a business transaction, e.g. login succeeded/failed).
func (w *Writer) WriteTenant(ctx context.Context, scope tenant.Scope, ev Event) error {
	return w.inTx(ctx, func(tx *sql.Tx) error { return w.WriteTenantTx(ctx, tx, scope, ev) })
}

// WriteOpsTx inserts one ops_audit_events row using tx.
func (w *Writer) WriteOpsTx(ctx context.Context, tx *sql.Tx, ev Event) error {
	if err := validateOpsEvent(ev); err != nil {
		return err
	}
	pr, err := prepare(ev, "oae_", w.createdAt(ev))
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO ops_audit_events
		(event_id, org_id, actor, action, target_type, target_id, before, after, ip, user_agent, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
		pr.id, nullable(ev.OrgID), ev.Actor, ev.Action, ev.TargetType, ev.TargetID,
		pr.before, pr.after, pr.ip, pr.userAgent, pr.createdAt)
	if err != nil {
		return fmt.Errorf("audit: insert ops_audit_events: %w", err)
	}
	return nil
}

// WriteOps inserts one ops audit event in its own transaction (e.g. catalog
// or ops-console changes only affecting platform-level data).
func (w *Writer) WriteOps(ctx context.Context, ev Event) error {
	return w.inTx(ctx, func(tx *sql.Tx) error { return w.WriteOpsTx(ctx, tx, ev) })
}

// WriteTenantAndOpsTx performs the dual write for an ops action that affects a
// tenant (ops-console §4.6, docs/operations/audit-and-privacy.md §1.1, §1.4):
// the ops_audit_events row carries the raw opu_... actor, while the
// tenant-visible audit_events row carries actor=ops_admin:<opu_id>. The
// tenant event's org comes from scope. Both rows are written in tx.
func (w *Writer) WriteTenantAndOpsTx(ctx context.Context, tx *sql.Tx, scope tenant.Scope, ev Event) error {
	if err := validateTenantEvent(scope, ev); err != nil {
		return err
	}
	const prefix = "ops_admin:"
	if !strings.HasPrefix(ev.Actor, prefix) || !strings.HasPrefix(strings.TrimPrefix(ev.Actor, prefix), "opu_") {
		return errf("audit: dual-write actor must be ops_admin:<opu_id>, got %q", ev.Actor)
	}
	opsEv := ev
	opsEv.Actor = strings.TrimPrefix(ev.Actor, prefix) // ops_audit_events.actor is opu_...
	opsEv.OrgID = scope.OrgID()
	if err := w.WriteOpsTx(ctx, tx, opsEv); err != nil {
		return err
	}
	tenantEv := ev
	tenantEv.OrgID = scope.OrgID()
	return w.WriteTenantTx(ctx, tx, scope, tenantEv)
}

// WriteTenantAndOps performs the dual write in its own transaction.
func (w *Writer) WriteTenantAndOps(ctx context.Context, scope tenant.Scope, ev Event) error {
	return w.inTx(ctx, func(tx *sql.Tx) error { return w.WriteTenantAndOpsTx(ctx, tx, scope, ev) })
}
