package audit_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/audit"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/partition"
	"github.com/poorCode/sass-platform/backend/internal/tenant"
)

var scopeA = mustScope("org_a")

func mustScope(org string) tenant.Scope {
	s, err := tenant.NewScope(org)
	if err != nil {
		panic(err)
	}
	return s
}

// T-AUD-03: email masking (`a***@example.com`) on before/after values.
func TestMaskEmail(t *testing.T) {
	t.Parallel()
	cases := []struct{ in, want string }{
		{"alice@example.com", "a***@example.com"},
		{"bob.smith+tag@sub.example.org", "b***@sub.example.org"},
		{"a@example.com", "a***@example.com"}, // local part length 1
		{"x@y", "x***@y"},                     // short domain
		{"longlocalpart@example.com", "l***@example.com"},
		{"", ""},
		{"not-an-email", "not-an-email"},                  // no @: unchanged
		{"@example.com", "@example.com"},                  // empty local part: unchanged
		{"ALICE@Example.COM", "A***@Example.COM"},         // preserve original case
		{"  alice@example.com  ", "  a***@example.com  "}, // preserve surrounding whitespace
	}
	for _, tc := range cases {
		if got := audit.MaskEmail(tc.in); got != tc.want {
			t.Errorf("MaskEmail(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestWhitelist_DropsDisallowedKeysAndNeverEmitsSecrets(t *testing.T) {
	t.Parallel()
	cases := []struct {
		action string
		in     map[string]any
		want   map[string]any
	}{
		{
			action: "api_key.created",
			in: map[string]any{
				"name": "ci", "status": "active", "last4": "abcd", "expires_at": nil,
				"plaintext": "sk-SECRETSECRETSECRETSECRETSECRETSECRETSECRETSECRET1234",
				"key_hash":  "deadbeef", "password": "hunter2",
			},
			want: map[string]any{"name": "ci", "status": "active", "last4": "abcd"},
		},
		{
			action: "invitation.created",
			in: map[string]any{
				"email": "alice@example.com", "role": "developer", "status": "pending",
				"token": "RAW-INVITE-TOKEN", "token_hash": "hash-abc",
			},
			want: map[string]any{"email": "a***@example.com", "role": "developer", "status": "pending"},
		},
		{
			action: "member.role_changed",
			in:     map[string]any{"role": "admin", "status": "active", "email": "alice@example.com", "user_id": "usr_1"},
			want:   map[string]any{"role": "admin", "status": "active"},
		},
		{
			action: "project.created",
			in:     map[string]any{"name": "default", "status": "active", "org_id": "org_a", "created_by": "usr_1"},
			want:   map[string]any{"name": "default", "status": "active"},
		},
		{
			action: "quota.updated",
			in:     map[string]any{"rpm": 600, "tpm": 200000, "concurrency": 50, "monthly_token_quota": 10000000, "org_id": "org_a"},
			want:   map[string]any{"rpm": 600, "tpm": 200000, "concurrency": 50, "monthly_token_quota": 10000000},
		},
		{
			action: "org.created",
			in:     map[string]any{"name": "Acme", "status": "active", "owner_email": "alice@example.com"},
			want:   map[string]any{"name": "Acme", "status": "active"},
		},
		{
			action: "user.disabled",
			in:     map[string]any{"status": "disabled", "password_hash": "$argon2id$...", "session_token": "xyz"},
			want:   map[string]any{"status": "disabled"},
		},
		{
			action: "user.password_reset",
			in:     map[string]any{"status": "active", "password": "new-password", "reset_token": "tok"},
			want:   map[string]any{"status": "active"},
		},
		{
			action: "model.created",
			in: map[string]any{
				"model_name": "gpt-x", "provider": "openai", "router_model_id": "openai/gpt-x",
				"modalities": []string{"text"}, "context_window": 128000, "max_output_tokens": 4096,
				"status": "active", "pt_multiplier_micro": int64(1500000), "api_key": "sk-nope",
			},
			want: map[string]any{
				"model_name": "gpt-x", "provider": "openai", "router_model_id": "openai/gpt-x",
				"modalities": []string{"text"}, "context_window": 128000, "max_output_tokens": 4096,
				"status": "active", "pt_multiplier_micro": int64(1500000),
			},
		},
		{
			action: "model.updated",
			in: map[string]any{
				"model_name": "gpt-x", "provider": "openai", "pt_multiplier_micro": int64(0),
				"api_key": "sk-nope", "password": "hunter2",
			},
			want: map[string]any{
				"model_name": "gpt-x", "provider": "openai", "pt_multiplier_micro": int64(0),
			},
		},
		{
			action: "model.price_added",
			in: map[string]any{
				"effective_from": "2026-01-01T00:00:00Z", "effective_to": nil,
				"input_price": 1000000, "output_price": 2000000, "cache_read_price": 250000,
				"effective_to_extra": "x",
			},
			want: map[string]any{
				"effective_from": "2026-01-01T00:00:00Z",
				"input_price":    1000000, "output_price": 2000000, "cache_read_price": 250000,
			},
		},
		{
			action: "login.succeeded",
			in:     map[string]any{"email": "alice@example.com", "password": "hunter2", "ip": "1.2.3.4"},
			want:   map[string]any{},
		},
		{
			action: "ops_admin.created",
			in:     map[string]any{"email": "ops@example.com", "status": "active", "password": "x"},
			want:   map[string]any{"email": "o***@example.com", "status": "active"},
		},
		{
			action: "privacy.deletion_request",
			in:     map[string]any{"user_id": "usr_1", "status": "disabled", "email": "alice@example.com"},
			want:   map[string]any{"user_id": "usr_1", "status": "disabled"},
		},
		{
			// Personal API Key events: before/after only last4/status/project_id;
			// plaintext and key hash are never whitelisted.
			action: "personal_api_key.create",
			in: map[string]any{
				"status": "active", "last4": "abcd", "project_id": "prj_1",
				"secret":   "sk-SECRETSECRETSECRETSECRETSECRETSECRETSECRETSECRET1234",
				"key_hash": "deadbeef", "user_id": "usr_1",
			},
			want: map[string]any{"status": "active", "last4": "abcd", "project_id": "prj_1"},
		},
		{
			action: "personal_api_key.rotate",
			in: map[string]any{
				"status": "revoked", "last4": "abcd", "project_id": "prj_1",
				"secret":   "sk-SECRETSECRETSECRETSECRETSECRETSECRETSECRETSECRET1234",
				"key_hash": "deadbeef",
			},
			want: map[string]any{"status": "revoked", "last4": "abcd", "project_id": "prj_1"},
		},
		{
			// Personal quota update: before/after only monthly_pt_micro and
			// source (set | default).
			action: "personal_quota.update",
			in: map[string]any{
				"monthly_pt_micro": 200000000, "source": "set",
				"user_id": "usr_1", "email": "alice@example.com", "updated_by": "usr_admin",
			},
			want: map[string]any{"monthly_pt_micro": 200000000, "source": "set"},
		},
		{
			// Quota Request create: only the requested amount, status and the
			// (length-capped) reason; approve/reject-only fields
			// (monthly_pt_micro/source/note) and user identifiers are dropped.
			action: "quota_request.create",
			in: map[string]any{
				"requested_pt_micro": 400000000, "status": "pending", "reason": "need more budget",
				"monthly_pt_micro": 400000000, "source": "set", "note": "stray note",
				"user_id": "usr_1", "email": "alice@example.com", "org_id": "org_a",
			},
			want: map[string]any{"requested_pt_micro": 400000000, "status": "pending", "reason": "need more budget"},
		},
		{
			// Quota Request cancel: status change only (with the requested
			// amount and reason); approve/reject-only fields are dropped.
			action: "quota_request.cancel",
			in: map[string]any{
				"requested_pt_micro": 400000000, "status": "cancelled", "reason": "changed my mind",
				"monthly_pt_micro": 400000000, "source": "set", "note": "stray note",
				"decided_by": "usr_1", "user_id": "usr_1",
			},
			want: map[string]any{"requested_pt_micro": 400000000, "status": "cancelled", "reason": "changed my mind"},
		},
		{
			// Quota Request approve: request fields plus the before/after
			// monthly quota + source of the member's Personal Quota.
			action: "quota_request.approve",
			in: map[string]any{
				"requested_pt_micro": 400000000, "monthly_pt_micro": 400000000, "source": "set",
				"status": "approved", "reason": "more calls",
				"user_id": "usr_1", "decided_by": "usr_admin", "email": "alice@example.com",
			},
			want: map[string]any{
				"requested_pt_micro": 400000000, "monthly_pt_micro": 400000000, "source": "set",
				"status": "approved", "reason": "more calls",
			},
		},
		{
			// Quota Request reject: no quota change; optional decision note.
			action: "quota_request.reject",
			in: map[string]any{
				"requested_pt_micro": 400000000, "status": "rejected", "reason": "more calls",
				"note": "use non-budget models", "user_id": "usr_1", "decided_by": "usr_admin",
			},
			want: map[string]any{
				"requested_pt_micro": 400000000, "status": "rejected", "reason": "more calls",
				"note": "use non-budget models",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.action, func(t *testing.T) {
			got := audit.Whitelist(tc.action, tc.in)
			if len(got) != len(tc.want) {
				t.Fatalf("Whitelist(%s) = %v, want %v", tc.action, got, tc.want)
			}
			for k, wantV := range tc.want {
				gotV, ok := got[k]
				if !ok {
					t.Errorf("missing key %q (got %v)", k, got)
					continue
				}
				// Compare via JSON for slices/numbers.
				gb, _ := json.Marshal(gotV)
				wb, _ := json.Marshal(wantV)
				if string(gb) != string(wb) {
					t.Errorf("key %q = %s, want %s", k, gb, wb)
				}
			}
			// No disallowed key may survive.
			for k := range got {
				if _, ok := tc.want[k]; !ok {
					t.Errorf("unexpected key %q in whitelisted output", k)
				}
			}
		})
	}
}

// Quota Request free text (reason / note) is user-supplied: the audit payload
// keeps only a length-capped summary (200 runes + …), never the full text.
func TestWhitelist_QuotaRequestTextIsTruncated(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("需", 500)
	got := audit.Whitelist("quota_request.reject", map[string]any{
		"requested_pt_micro": 1, "status": "rejected", "reason": long, "note": long,
	})
	reason, _ := got["reason"].(string)
	note, _ := got["note"].(string)
	if r := []rune(reason); len(r) != 201 || r[200] != '…' {
		t.Fatalf("reason = %d runes ending %q, want 200 runes + …", len(r), r[len(r)-1])
	}
	if n := []rune(note); len(n) != 201 || n[200] != '…' {
		t.Fatalf("note = %d runes, want 200 runes + …", len(n))
	}
	// Short text passes through unchanged.
	short := audit.Whitelist("quota_request.create", map[string]any{"reason": "短理由"})
	if short["reason"] != "短理由" {
		t.Fatalf("short reason = %v, want unchanged", short["reason"])
	}
}

func TestWhitelist_UnknownActionReturnsEmpty(t *testing.T) {
	t.Parallel()
	got := audit.Whitelist("some.unknown.action", map[string]any{"password": "x", "name": "y"})
	if len(got) != 0 {
		t.Fatalf("Whitelist(unknown) = %v, want empty (fail closed)", got)
	}
}

func TestWhitelist_NilInputReturnsNil(t *testing.T) {
	t.Parallel()
	if got := audit.Whitelist("project.created", nil); got != nil {
		t.Fatalf("Whitelist(nil) = %v, want nil", got)
	}
}

func TestWriter_WritesTenantAuditEvent(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	ctx := context.Background()

	w := audit.NewWriter(db)
	ev := audit.Event{
		OrgID:      "org_a",
		Actor:      "usr_1",
		Action:     "project.created",
		TargetType: "project",
		TargetID:   "prj_1",
		Before:     nil,
		After:      map[string]any{"name": "default", "status": "active", "password": "hunter2"},
		IP:         "203.0.113.10",
		UserAgent:  "Mozilla/5.0",
	}
	if err := w.WriteTenant(ctx, scopeA, ev); err != nil {
		t.Fatalf("WriteTenant: %v", err)
	}

	var eventID, actor, action, targetType, targetID, ip, ua string
	var before, after []byte
	if err := db.QueryRow(`SELECT event_id, actor, action, target_type, target_id, before, after, ip, user_agent
		FROM audit_events`).Scan(&eventID, &actor, &action, &targetType, &targetID, &before, &after, &ip, &ua); err != nil {
		t.Fatalf("query audit_events: %v", err)
	}
	if !strings.HasPrefix(eventID, "aev_") {
		t.Errorf("event_id = %q, want aev_ prefix", eventID)
	}
	if actor != "usr_1" || action != "project.created" || targetType != "project" || targetID != "prj_1" {
		t.Errorf("fields = %q %q %q %q", actor, action, targetType, targetID)
	}
	if before != nil {
		t.Errorf("before = %s, want NULL", before)
	}
	var afterMap map[string]any
	if err := json.Unmarshal(after, &afterMap); err != nil {
		t.Fatalf("after json: %v", err)
	}
	if _, ok := afterMap["password"]; ok {
		t.Errorf("password leaked into audit after: %s", after)
	}
	if afterMap["name"] != "default" {
		t.Errorf("after = %s", after)
	}
	if ip != "203.0.113.10" || ua != "Mozilla/5.0" {
		t.Errorf("ip/ua = %q/%q", ip, ua)
	}
}

func TestWriter_TruncatesUserAgentAndMasksEmailValues(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	ctx := context.Background()

	w := audit.NewWriter(db)
	ev := audit.Event{
		OrgID:      "org_a",
		Actor:      "system",
		Action:     "invitation.created",
		TargetType: "invitation",
		TargetID:   "inv_1",
		After:      map[string]any{"email": "alice@example.com", "role": "owner", "status": "pending"},
		UserAgent:  strings.Repeat("u", 600),
	}
	if err := w.WriteTenant(ctx, scopeA, ev); err != nil {
		t.Fatalf("WriteTenant: %v", err)
	}
	var ua string
	var after []byte
	if err := db.QueryRow(`SELECT user_agent, after FROM audit_events`).Scan(&ua, &after); err != nil {
		t.Fatal(err)
	}
	if len(ua) != 512 {
		t.Fatalf("user_agent length = %d, want 512", len(ua))
	}
	if !strings.Contains(string(after), "a***@example.com") || strings.Contains(string(after), "alice@example.com") {
		t.Fatalf("email not masked in audit after: %s", after)
	}
}

func TestWriter_WriteOpsEventAndDualWrite(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	ctx := context.Background()

	w := audit.NewWriter(db)
	// Model change: ops_audit_events only (docs/operations/audit-and-privacy.md §1.4).
	if err := w.WriteOps(ctx, audit.Event{
		Actor:      "system",
		Action:     "model.created",
		TargetType: "model",
		TargetID:   "mdl_1",
		Before:     map[string]any{"model_name": "gpt-x"},
		After:      map[string]any{"model_name": "gpt-x", "status": "active"},
	}); err != nil {
		t.Fatalf("WriteOps: %v", err)
	}

	// Affecting a tenant: dual write ops_audit_events + audit_events with
	// actor=ops_admin:<opu_id> (docs/architecture/ops-console.md §4.6, T-AUD-08).
	if err := w.WriteTenantAndOps(ctx, scopeA, audit.Event{
		Actor:      "ops_admin:opu_1",
		Action:     "org.suspended",
		TargetType: "org",
		TargetID:   "org_a",
		Before:     map[string]any{"status": "active"},
		After:      map[string]any{"status": "suspended"},
	}); err != nil {
		t.Fatalf("WriteTenantAndOps: %v", err)
	}

	// The ops row carries the raw opu_... actor, the tenant row the
	// ops_admin:<opu_id> form (docs/architecture/ops-console.md §4.6).
	var opsActor string
	if err := db.QueryRow(`SELECT actor FROM ops_audit_events WHERE action = 'org.suspended'`).Scan(&opsActor); err != nil {
		t.Fatal(err)
	}
	if opsActor != "opu_1" {
		t.Fatalf("ops_audit_events.actor = %q, want opu_1", opsActor)
	}

	var opsCount, tenantCount int
	if err := db.QueryRow(`SELECT count(*) FROM ops_audit_events`).Scan(&opsCount); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT count(*) FROM audit_events`).Scan(&tenantCount); err != nil {
		t.Fatal(err)
	}
	if opsCount != 2 || tenantCount != 1 {
		t.Fatalf("ops=%d tenant=%d, want ops=2 tenant=1", opsCount, tenantCount)
	}
	var actor, action string
	if err := db.QueryRow(`SELECT actor, action FROM audit_events`).Scan(&actor, &action); err != nil {
		t.Fatal(err)
	}
	if actor != "ops_admin:opu_1" || action != "org.suspended" {
		t.Fatalf("tenant audit row = %q %q", actor, action)
	}
	var eventID string
	if err := db.QueryRow(`SELECT event_id FROM ops_audit_events WHERE action = 'model.created'`).Scan(&eventID); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(eventID, "oae_") {
		t.Fatalf("ops event_id = %q, want oae_ prefix", eventID)
	}
}

func TestWriter_InTxRollsBackWhenAuditWriteFails(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	ctx := context.Background()

	// T-AUD-08: audit write and business change share one transaction; a
	// failing audit write rolls the business change back (caller returns 500
	// internal_error and must not commit).
	if _, err := db.Exec(`INSERT INTO organizations (id, name) VALUES ('org_a', 'A')`); err != nil {
		t.Fatal(err)
	}
	w := audit.NewWriter(db)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO projects (id, org_id, name) VALUES ('prj_1', 'org_a', 'default')`); err != nil {
		t.Fatal(err)
	}
	// Force the audit insert to fail: a cancelled context makes the INSERT
	// error out, so the business change in the same transaction must roll back.
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	err = w.WriteTenantTx(cancelled, tx, scopeA, audit.Event{
		Actor: "usr_1", Action: "project.created",
		TargetType: "project", TargetID: "prj_1",
		After: map[string]any{"name": "default", "status": "active"},
	})
	if err == nil {
		t.Fatal("WriteTenantTx with cancelled context returned nil, want error")
	}
	_ = tx.Rollback()

	var n int
	if err := db.QueryRow(`SELECT count(*) FROM projects WHERE id = 'prj_1'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("business change survived rollback: %d rows", n)
	}
}

func TestWriter_RequiresOrgIDAndAction(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	ctx := context.Background()
	w := audit.NewWriter(db)

	if err := w.WriteTenant(ctx, tenant.Scope{}, audit.Event{Actor: "usr_1", Action: "project.created", TargetType: "project", TargetID: "prj_1"}); !errors.Is(err, tenant.ErrEmptyOrg) {
		t.Fatalf("WriteTenant with zero scope err = %v, want ErrEmptyOrg", err)
	}
	if err := w.WriteTenant(ctx, mustScope("org_a"), audit.Event{OrgID: "org_b", Actor: "usr_1", Action: "project.created", TargetType: "project", TargetID: "prj_1"}); err == nil {
		t.Fatal("WriteTenant accepted an event whose org_id differs from the scope")
	}
	if err := w.WriteTenant(ctx, scopeA, audit.Event{Actor: "usr_1", TargetType: "project", TargetID: "prj_1"}); err == nil {
		t.Fatal("WriteTenant accepted an event without action")
	}
}

func TestMaskEmail_PreservesSingleCharLocalPart(t *testing.T) {
	t.Parallel()
	if got := audit.MaskEmail("a@example.com"); got != "a***@example.com" {
		t.Fatalf("MaskEmail(a@example.com) = %q, want a***@example.com", got)
	}
}

func TestWriter_ValidatesDualWriteActor(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	ctx := context.Background()
	w := audit.NewWriter(db)
	// Dual-write tenant events must carry the ops_admin:<opu_id> actor form.
	err := w.WriteTenantAndOps(ctx, scopeA, audit.Event{
		Actor: "usr_1", Action: "org.suspended", TargetType: "org", TargetID: "org_a",
	})
	var appErr *audit.Error
	if err == nil {
		t.Fatal("WriteTenantAndOps accepted actor without ops_admin prefix")
	}
	if !errors.As(err, &appErr) {
		t.Fatalf("expected *audit.Error, got %T: %v", err, err)
	}
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM audit_events`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("rejected event was written: %d", n)
	}
}

// TestWhitelist_EveryContractActionIsListed exercises every action in
// docs/operations/audit-and-privacy.md §1.3 and asserts that secret-bearing
// keys are never emitted and only whitelisted keys survive (T-AUD-02).
func TestWhitelist_EveryContractActionIsListed(t *testing.T) {
	t.Parallel()
	secrets := map[string]any{
		"password":      "hunter2-secret",
		"password_hash": "$argon2id$v=19$m=65536,t=3,p=4$abc",
		"session_token": "raw-session-token",
		"invite_token":  "raw-invite-token",
		"reset_token":   "raw-reset-token",
		"token_hash":    "hash-of-token",
		"plaintext":     "sk-" + strings.Repeat("A", 43),
		"api_key":       "sk-" + strings.Repeat("B", 43),
		"authorization": "Bearer abc.def.ghi",
		"cookie":        "__Host-session=abc123",
	}
	actions := []string{
		"api_key.created", "api_key.rotated", "api_key.renamed", "api_key.disabled",
		"api_key.enabled", "api_key.revoked",
		"member.role_changed", "member.removed", "member.left",
		"invitation.created", "invitation.resent", "invitation.accepted", "invitation.revoked",
		"project.created", "project.renamed", "project.archived", "project.unarchived", "project.deleted",
		"quota.updated", "personal_quota.update",
		"org.created", "org.renamed", "org.suspended", "org.resumed",
		"user.disabled", "user.enabled", "user.password_reset",
		"model.created", "model.updated", "model.status_changed", "model.price_added",
		"ops_admin.created", "ops_admin.disabled", "ops_admin.enabled", "ops_admin.password_reset",
		"login.succeeded", "login.failed", "logout", "password.changed", "session.org_switched",
		"privacy.deletion_request",
	}
	// Plausible safe values for every whitelisted key used across the table.
	benign := map[string]any{
		"name": "ci", "status": "active", "last4": "abcd", "expires_at": "2027-01-01T00:00:00Z",
		"email": "alice@example.com", "role": "developer", "rpm": 600, "tpm": 200000,
		"concurrency": 50, "monthly_token_quota": 10000000, "model_name": "gpt-x",
		"provider": "openai", "router_model_id": "openai/gpt-x", "modalities": []string{"text"},
		"context_window": 128000, "max_output_tokens": 4096, "deprecated_at": nil,
		"pt_multiplier_micro": 1500000,
		"effective_from":      "2026-01-01T00:00:00Z", "effective_to": nil,
		"input_price": 1000000, "output_price": 2000000, "cache_read_price": 250000,
		"cache_write_price": nil, "reasoning_price": nil, "user_id": "usr_1",
		"monthly_pt_micro": 200000000, "source": "set",
	}
	for _, action := range actions {
		in := map[string]any{}
		for k, v := range benign {
			in[k] = v
		}
		for k, v := range secrets {
			in[k] = v
		}
		out := audit.Whitelist(action, in)
		// Every output key must be one of the known safe keys; secrets never survive.
		for k, v := range out {
			if _, secret := secrets[k]; secret {
				t.Errorf("%s: secret key %q survived whitelist: v=%v", action, k, v)
			}
			if _, ok := benign[k]; !ok {
				t.Errorf("%s: unexpected key %q in output", action, k)
			}
			if k == "email" {
				if s, ok := v.(string); ok && s == "alice@example.com" {
					t.Errorf("%s: email not masked: %v", action, v)
				}
			}
		}
	}
}

func TestAuditFailureMapsToInternalError(t *testing.T) {
	t.Parallel()
	// T-AUD-08: when the audit write fails, the handler layer must return 500
	// internal_error (never silently drop the audit).
	var appErr *apperror.Error
	err := fmt.Errorf("audit: insert audit_events: %w", errors.New("permission denied for table audit_events"))
	if !errors.As(err, &appErr) {
		status, body := apperror.Handler(context.Background(), err)
		if status != 500 {
			t.Fatalf("status = %d, want 500", status)
		}
		b, _ := json.Marshal(body)
		if !strings.Contains(string(b), `"code":"internal_error"`) {
			t.Fatalf("error body = %s, want internal_error", b)
		}
		if strings.Contains(string(b), "permission denied") {
			t.Fatalf("internal detail leaked: %s", b)
		}
	}
}

// Review A19: when an Event omits CreatedAt, the writer stamps the time from
// its injected clock (NewWriterWithNow) instead of wall time, so audit rows
// stay consistent with the business rows written under a fake clock.
func TestWriter_UsesInjectedClockForDefaultCreatedAt(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	ctx := context.Background()
	fakeNow := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	// Ensure the audit partition for the fake-clock month exists.
	if _, err := partition.EnsureMonth(ctx, db, "audit_events", fakeNow); err != nil {
		t.Fatal(err)
	}
	if _, err := partition.EnsureMonth(ctx, db, "ops_audit_events", fakeNow); err != nil {
		t.Fatal(err)
	}
	w := audit.NewWriterWithNow(db, func() time.Time { return fakeNow })
	if err := w.WriteTenant(ctx, scopeA, audit.Event{
		Actor: "usr_1", Action: "project.created", TargetType: "project", TargetID: "prj_1",
	}); err != nil {
		t.Fatalf("WriteTenant: %v", err)
	}
	var createdAt time.Time
	if err := db.QueryRow(`SELECT created_at FROM audit_events`).Scan(&createdAt); err != nil {
		t.Fatal(err)
	}
	if !createdAt.UTC().Equal(fakeNow) {
		t.Fatalf("created_at = %v, want injected clock %v", createdAt.UTC(), fakeNow)
	}
	// An explicit Event.CreatedAt still wins over the writer's clock.
	explicit := time.Date(2026, 6, 2, 8, 0, 0, 0, time.UTC)
	if err := w.WriteTenant(ctx, scopeA, audit.Event{
		Actor: "usr_1", Action: "project.created", TargetType: "project", TargetID: "prj_2", CreatedAt: explicit,
	}); err != nil {
		t.Fatalf("WriteTenant explicit: %v", err)
	}
	if err := db.QueryRow(`SELECT created_at FROM audit_events WHERE target_id = 'prj_2'`).Scan(&createdAt); err != nil {
		t.Fatal(err)
	}
	if !createdAt.UTC().Equal(explicit) {
		t.Fatalf("explicit created_at = %v, want %v", createdAt.UTC(), explicit)
	}
	// Ops writes follow the same writer clock.
	if err := w.WriteOps(ctx, audit.Event{
		Actor: "system", Action: "model.created", TargetType: "model", TargetID: "mdl_1",
	}); err != nil {
		t.Fatalf("WriteOps: %v", err)
	}
	if err := db.QueryRow(`SELECT created_at FROM ops_audit_events`).Scan(&createdAt); err != nil {
		t.Fatal(err)
	}
	if !createdAt.UTC().Equal(fakeNow) {
		t.Fatalf("ops created_at = %v, want injected clock %v", createdAt.UTC(), fakeNow)
	}
}
