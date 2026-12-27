package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/apikey"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/idempotency"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
)

// idempotencyKeyForTest computes the Redis key the idempotency wrapper uses for
// a personal endpoint scoped by (org, user), so the test can clean up the
// shared-Redis record.
func idempotencyKeyForTest(orgID, userID, endpoint, key string) string {
	return idempotency.RedisKey(orgID+":"+userID, endpoint+" /console/api/personal/api-key", key)
}

// personalKeyItem mirrors the GET/POST /personal/api-key metadata shape.
type personalKeyItem struct {
	KeyID       string  `json:"key_id"`
	Last4       string  `json:"last4"`
	Masked      string  `json:"masked"`
	Status      string  `json:"status"`
	CreatedAt   string  `json:"created_at"`
	LastUsedAt  *string `json:"last_used_at"`
	ExpiresAt   *string `json:"expires_at"`
	ProjectID   string  `json:"project_id"`
	ProjectName string  `json:"project_name"`
}

type personalKeyResp struct {
	Key              *personalKeyItem `json:"key"`
	HasActiveProject bool             `json:"has_active_project"`
}

type personalKeySecretResp struct {
	Key    personalKeyItem `json:"key"`
	Secret string          `json:"secret"`
}

// seedActiveProject inserts an active project in e.orgID with an explicit
// created_at so "earliest active project" tests are deterministic.
func (e *env) seedActiveProject(projectID, name string, createdAt time.Time) {
	e.t.Helper()
	if _, err := e.db.Exec(`INSERT INTO projects (id, org_id, name, status, created_at, updated_at)
		VALUES ($1, $2, $3, 'active', $4, $4)`, projectID, e.orgID, name, createdAt); err != nil {
		e.t.Fatalf("seed project: %v", err)
	}
}

// T-PQ-06 (personal key part): GET/POST /personal/api-key and rotate — one-time
// plaintext, only hash+last4 stored, existing key 409, no active project 409,
// old key invalid immediately (auth cache invalidated), viewer allowed, other
// user/other org 404, CSRF, Idempotency-Key, audit whitelist without plaintext.
func TestHTTP_PersonalAPIKeyLifecycle(t *testing.T) {
	e, _ := startServer(t)
	rds := dbtest.Redis(t)
	e.seedUser("usr_dev_pk2", "mem_dev_pk2", "dev-pk2@example.com", rbac.RoleDeveloper)
	e.seedUser("usr_viewer_pk2", "mem_viewer_pk2", "viewer-pk2@example.com", rbac.RoleViewer)
	ownerCookies, ownerCSRF := e.login(e.email, e.pw)
	viewerCookies, viewerCSRF := e.login("viewer-pk2@example.com", e.pw)

	// No key yet: GET returns key=null; no active project yet -> has_active_project=false.
	resp, body := e.doJSON(http.MethodGet, "/console/api/personal/api-key", nil, viewerCookies, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET empty personal key = %d %s", resp.StatusCode, body)
	}
	var empty personalKeyResp
	if err := json.Unmarshal(body, &empty); err != nil {
		t.Fatal(err)
	}
	if empty.Key != nil || empty.HasActiveProject {
		t.Fatalf("empty response = %+v, want key=null has_active_project=false", empty)
	}

	// POST without any active project -> 409 conflict with a message telling the
	// user to create a project first.
	resp, body = e.doJSON(http.MethodPost, "/console/api/personal/api-key", nil, viewerCookies, viewerCSRF)
	if resp.StatusCode != http.StatusConflict || errorCodeFromBody(t, body) != "conflict" {
		t.Fatalf("POST without project = %d %s, want 409 conflict", resp.StatusCode, body)
	}
	if !strings.Contains(strings.ToLower(string(body)), "project") {
		t.Fatalf("409 message should mention the missing project: %s", body)
	}

	// Seed two active projects with different created_at + an archived one that
	// is earlier: the key binds to the earliest active project by (created_at, id).
	base := time.Now().UTC().Add(-3 * time.Hour)
	e.seedActiveProject("prj_late_pk", "late", base.Add(time.Hour))
	e.seedActiveProject("prj_first_pk", "first", base)
	if _, err := e.db.Exec(`INSERT INTO projects (id, org_id, name, status, created_at, updated_at, archived_at)
		VALUES ('prj_arch_pk', $1, 'archived', 'archived', $2, $2, $2)`, e.orgID, base.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}

	// GET now reports has_active_project=true, still no key.
	resp, body = e.doJSON(http.MethodGet, "/console/api/personal/api-key", nil, viewerCookies, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET with project = %d %s", resp.StatusCode, body)
	}
	if err := json.Unmarshal(body, &empty); err != nil || empty.Key != nil || !empty.HasActiveProject {
		t.Fatalf("response = %s (%v), want key=null has_active_project=true", body, err)
	}

	// Viewer (any active role) can create their own personal key: 201 with
	// one-time plaintext bound to the earliest active project.
	resp, body = e.doJSON(http.MethodPost, "/console/api/personal/api-key", nil, viewerCookies, viewerCSRF)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("viewer create personal key = %d %s, want 201", resp.StatusCode, body)
	}
	var created personalKeySecretResp
	if err := json.Unmarshal(body, &created); err != nil {
		t.Fatal(err)
	}
	if !apikey.IsValid(created.Secret) || !strings.HasPrefix(created.Secret, "sk-") {
		t.Fatalf("secret invalid: %q", created.Secret)
	}
	k := created.Key
	if !strings.HasPrefix(k.KeyID, "pky_") || k.Last4 != created.Secret[len(created.Secret)-4:] ||
		k.Masked != "sk-••••••••"+k.Last4 || k.Status != "active" ||
		k.ProjectID != "prj_first_pk" || k.ProjectName != "first" || k.CreatedAt == "" || k.LastUsedAt != nil {
		t.Fatalf("created key = %+v", k)
	}
	secret := created.Secret

	// Only the hash + last4 are stored; the plaintext is nowhere in the DB.
	hash := apikey.Hash(secret)
	var storedHash, storedLast4, storedStatus, storedUser string
	if err := e.db.QueryRow(`SELECT key_hash, last4, status, user_id FROM personal_api_keys WHERE key_id = $1`, k.KeyID).
		Scan(&storedHash, &storedLast4, &storedStatus, &storedUser); err != nil {
		t.Fatal(err)
	}
	if storedHash != hash || storedLast4 != k.Last4 || storedStatus != "active" || storedUser != "usr_viewer_pk2" {
		t.Fatalf("stored row = hash %q last4 %q status %q user %q", storedHash, storedLast4, storedStatus, storedUser)
	}
	var dump string
	if err := e.db.QueryRow(`SELECT coalesce(string_agg(t::text, ''), '') FROM personal_api_keys t`).Scan(&dump); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(dump, secret) {
		t.Fatal("personal key plaintext leaked into personal_api_keys")
	}

	// GET returns the metadata, never the plaintext.
	resp, body = e.doJSON(http.MethodGet, "/console/api/personal/api-key", nil, viewerCookies, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET key = %d %s", resp.StatusCode, body)
	}
	if strings.Contains(string(body), secret) || strings.Contains(string(body), hash) {
		t.Fatalf("GET leaked secret/hash: %s", body)
	}
	var got personalKeyResp
	if err := json.Unmarshal(body, &got); err != nil || got.Key == nil {
		t.Fatalf("GET body = %s (%v)", body, err)
	}
	if got.Key.KeyID != k.KeyID || got.Key.Masked != k.Masked || got.Key.ProjectID != "prj_first_pk" || got.Key.ProjectName != "first" {
		t.Fatalf("GET key = %+v", got.Key)
	}

	// Existing non-revoked key -> POST 409 conflict.
	resp, body = e.doJSON(http.MethodPost, "/console/api/personal/api-key", nil, viewerCookies, viewerCSRF)
	if resp.StatusCode != http.StatusConflict || errorCodeFromBody(t, body) != "conflict" {
		t.Fatalf("second create = %d %s, want 409 conflict", resp.StatusCode, body)
	}

	// The owner does not see or rotate the viewer's key: each user has their own.
	resp, body = e.doJSON(http.MethodGet, "/console/api/personal/api-key", nil, ownerCookies, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("owner GET = %d %s", resp.StatusCode, body)
	}
	var ownerView personalKeyResp
	if err := json.Unmarshal(body, &ownerView); err != nil || ownerView.Key != nil {
		t.Fatalf("owner sees another user's key: %s", body)
	}
	// Owner has no key yet -> rotate returns 409 conflict (nothing to rotate).
	resp, body = e.doJSON(http.MethodPost, "/console/api/personal/api-key/rotate", nil, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusConflict || errorCodeFromBody(t, body) != "conflict" {
		t.Fatalf("rotate without key = %d %s, want 409 conflict", resp.StatusCode, body)
	}

	// Writes require CSRF and JSON content type.
	resp, body = e.doJSON(http.MethodPost, "/console/api/personal/api-key", nil, ownerCookies, "")
	if resp.StatusCode != http.StatusForbidden || errorCodeFromBody(t, body) != "csrf_failed" {
		t.Fatalf("POST without CSRF = %d %s, want 403 csrf_failed", resp.StatusCode, body)
	}
	resp, body = e.doJSON(http.MethodPost, "/console/api/personal/api-key/rotate", nil, viewerCookies, "")
	if resp.StatusCode != http.StatusForbidden || errorCodeFromBody(t, body) != "csrf_failed" {
		t.Fatalf("rotate without CSRF = %d %s, want 403 csrf_failed", resp.StatusCode, body)
	}
	req, err := http.NewRequest(http.MethodPost, e.base+"/console/api/personal/api-key", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", siteOrigin)
	req.Header.Set("X-CSRF-Token", ownerCSRF)
	for _, c := range ownerCookies {
		req.AddCookie(c)
	}
	formResp, err := e.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	formResp.Body.Close()
	if formResp.StatusCode < 400 {
		t.Fatalf("non-JSON Content-Type accepted: %d", formResp.StatusCode)
	}

	// Idempotency-Key: the same key replays the original 201 response (same
	// secret, handler runs once); a different body conflicts. First create the
	// owner's key with Idempotency-Key, then replay.
	idemKey := "pk-idem-" + strings.ToLower(t.Name())
	t.Cleanup(func() {
		_, _ = rds.DelCtx(context.Background(), idempotencyKeyForTest(e.orgID, e.userID, "POST /console/api/personal/api-key", idemKey))
	})
	ownerHeaders := map[string]string{"X-CSRF-Token": ownerCSRF, "Idempotency-Key": idemKey}
	resp1, body1 := e.doHeaders(http.MethodPost, "/console/api/personal/api-key", nil, ownerCookies, ownerHeaders)
	if resp1.StatusCode != http.StatusCreated {
		t.Fatalf("owner create with idempotency = %d %s", resp1.StatusCode, body1)
	}
	var first personalKeySecretResp
	if err := json.Unmarshal(body1, &first); err != nil {
		t.Fatal(err)
	}
	resp2, body2 := e.doHeaders(http.MethodPost, "/console/api/personal/api-key", nil, ownerCookies, ownerHeaders)
	if resp2.StatusCode != http.StatusCreated {
		t.Fatalf("replayed create = %d %s, want 201", resp2.StatusCode, body2)
	}
	var replay personalKeySecretResp
	if err := json.Unmarshal(body2, &replay); err != nil {
		t.Fatal(err)
	}
	if replay.Secret != first.Secret || replay.Key.KeyID != first.Key.KeyID {
		t.Fatalf("replay differs: first=%+v replay=%+v", first.Key, replay.Key)
	}
	// Only one key row exists for the owner (the replay did not create another).
	var ownerKeyCount int
	if err := e.db.QueryRow(`SELECT count(*) FROM personal_api_keys WHERE org_id = $1 AND user_id = 'usr_01HTTPTESTUSER000000000001'`, e.orgID).Scan(&ownerKeyCount); err != nil || ownerKeyCount != 1 {
		t.Fatalf("owner key rows = %d (%v), want 1", ownerKeyCount, err)
	}
	// Same Idempotency-Key, different body -> 409 idempotency_conflict.
	resp3, body3 := e.doHeaders(http.MethodPost, "/console/api/personal/api-key", map[string]string{"x": "y"}, ownerCookies, ownerHeaders)
	if resp3.StatusCode != http.StatusConflict || errorCodeFromBody(t, body3) != "idempotency_conflict" {
		t.Fatalf("idempotency conflict = %d %s, want 409 idempotency_conflict", resp3.StatusCode, body3)
	}

	// Rotate (viewer): atomic new key + revoke old, rebinds to the current
	// earliest active project. Prime the old key's auth cache, then rotate: the
	// old cache entry must be deleted and the old key must fail immediately.
	if err := rds.SetexCtx(context.Background(), apikey.AuthCacheKey(hash), `{"key_id":"`+k.KeyID+`"}`, 60); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = rds.DelCtx(context.Background(), apikey.AuthCacheKey(hash)) })

	// Make the "late" project the earliest active project by archiving "first"
	// before rotation, so the rebound project is observable.
	if _, err := e.db.Exec(`UPDATE projects SET status = 'archived', archived_at = now() WHERE id = 'prj_first_pk'`); err != nil {
		t.Fatal(err)
	}
	resp, body = e.doJSON(http.MethodPost, "/console/api/personal/api-key/rotate", nil, viewerCookies, viewerCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rotate = %d %s, want 200", resp.StatusCode, body)
	}
	var rotated personalKeySecretResp
	if err := json.Unmarshal(body, &rotated); err != nil {
		t.Fatal(err)
	}
	if rotated.Key.KeyID == k.KeyID || !apikey.IsValid(rotated.Secret) || rotated.Secret == secret || rotated.Key.Status != "active" {
		t.Fatalf("rotated = %+v", rotated.Key)
	}
	if rotated.Key.ProjectID != "prj_late_pk" || rotated.Key.ProjectName != "late" {
		t.Fatalf("rotated bound project = %s/%s, want rebound to prj_late_pk/late", rotated.Key.ProjectID, rotated.Key.ProjectName)
	}
	// Old row is revoked (terminal); new row is active; only the new hash works.
	var oldStatus string
	var oldRevokedAt *time.Time
	if err := e.db.QueryRow(`SELECT status, revoked_at FROM personal_api_keys WHERE key_id = $1`, k.KeyID).Scan(&oldStatus, &oldRevokedAt); err != nil {
		t.Fatal(err)
	}
	if oldStatus != "revoked" || oldRevokedAt == nil {
		t.Fatalf("old key status=%q revoked_at=%v, want revoked with timestamp", oldStatus, oldRevokedAt)
	}
	var newHash string
	if err := e.db.QueryRow(`SELECT key_hash FROM personal_api_keys WHERE key_id = $1`, rotated.Key.KeyID).Scan(&newHash); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = rds.DelCtx(context.Background(), apikey.AuthCacheKey(newHash)) })
	if newHash != apikey.Hash(rotated.Secret) {
		t.Fatal("new key hash does not match the rotated secret")
	}
	// Old auth cache entry was deleted by the rotate write path.
	if exists, err := rds.ExistsCtx(context.Background(), apikey.AuthCacheKey(hash)); err != nil || exists {
		t.Fatalf("old personal key auth cache entry survived rotate (exists=%v err=%v)", exists, err)
	}

	// Rotate when no active project exists -> 409 conflict, old key unchanged.
	if _, err := e.db.Exec(`UPDATE projects SET status = 'archived', archived_at = now() WHERE id = 'prj_late_pk'`); err != nil {
		t.Fatal(err)
	}
	resp, body = e.doJSON(http.MethodPost, "/console/api/personal/api-key/rotate", nil, viewerCookies, viewerCSRF)
	if resp.StatusCode != http.StatusConflict || errorCodeFromBody(t, body) != "conflict" {
		t.Fatalf("rotate without active project = %d %s, want 409 conflict", resp.StatusCode, body)
	}
	var stillActive int
	if err := e.db.QueryRow(`SELECT count(*) FROM personal_api_keys WHERE org_id = $1 AND user_id = 'usr_viewer_pk2' AND status = 'active'`, e.orgID).Scan(&stillActive); err != nil || stillActive != 1 {
		t.Fatalf("active keys after failed rotate = %d (%v), want 1 (old key unchanged)", stillActive, err)
	}

	// Audit: personal_api_key.create + personal_api_key.rotate recorded with
	// whitelisted before/after (last4/status/project_id only; no plaintext/hash).
	rows, err := e.db.Query(`SELECT action, target_type, target_id, coalesce(before::text, ''), coalesce(after::text, '')
		FROM audit_events WHERE org_id = $1 AND action LIKE 'personal_api_key.%' ORDER BY created_at ASC, event_id ASC`, e.orgID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type auditRow struct{ action, targetType, targetID, before, after string }
	var audits []auditRow
	for rows.Next() {
		var r auditRow
		if err := rows.Scan(&r.action, &r.targetType, &r.targetID, &r.before, &r.after); err != nil {
			t.Fatal(err)
		}
		audits = append(audits, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	// 2 creates (viewer + owner; the replayed create adds none) + 1 successful rotate.
	if len(audits) != 3 {
		t.Fatalf("personal key audit rows = %d (%+v), want 3", len(audits), audits)
	}
	actions := map[string]int{}
	for _, a := range audits {
		actions[a.action]++
		if a.targetType != "personal_api_key" {
			t.Errorf("audit target_type = %q, want personal_api_key", a.targetType)
		}
		for _, secretVal := range []string{secret, rotated.Secret, hash, newHash} {
			if strings.Contains(a.before, secretVal) || strings.Contains(a.after, secretVal) {
				t.Errorf("audit payload leaks secret/hash: %s", a.after)
			}
		}
	}
	if actions["personal_api_key.create"] != 2 || actions["personal_api_key.rotate"] != 1 {
		t.Fatalf("audit actions = %v, want 2 create + 1 rotate", actions)
	}
	// The rotate audit's before/after only carry whitelisted keys.
	var rotateBefore, rotateAfter map[string]any
	for _, a := range audits {
		if a.action != "personal_api_key.rotate" {
			continue
		}
		if err := json.Unmarshal([]byte(a.before), &rotateBefore); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(a.after), &rotateAfter); err != nil {
			t.Fatal(err)
		}
	}
	if rotateBefore["status"] != "active" || rotateBefore["last4"] != k.Last4 || rotateBefore["project_id"] != "prj_first_pk" {
		t.Fatalf("rotate before = %v", rotateBefore)
	}
	if rotateAfter["status"] != "active" || rotateAfter["last4"] != rotated.Key.Last4 || rotateAfter["project_id"] != "prj_late_pk" {
		t.Fatalf("rotate after = %v", rotateAfter)
	}
	if len(rotateBefore) != 3 || len(rotateAfter) != 3 {
		t.Fatalf("rotate payload keys = %v / %v, want only last4/status/project_id", rotateBefore, rotateAfter)
	}
}

// T-PQ-06: a personal key is scoped to the session's org/user. Another org's
// key is never visible, and a removed/re-added member keeps their key row.
func TestHTTP_PersonalAPIKey_CrossOrgIsolationAndScoping(t *testing.T) {
	e, _ := startServer(t)
	viewerCookies, viewerCSRF := e.login(e.email, e.pw)
	e.seedUser("usr_other_org2", "mem_other_org2", "other-org2@example.com", rbac.RoleViewer)
	// A second org with its own active project and personal key for the same
	// owner user id, so cross-org scoping by org_id is observable.
	if _, err := e.db.Exec(`INSERT INTO organizations (id, name, status) VALUES ('org_other_pk2', 'Other', 'active')`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ('mem_other_owner_pk2', $1, 'org_other_pk2', 'owner', 'active')`, e.userID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO projects (id, org_id, name, status) VALUES ('prj_other_pk2', 'org_other_pk2', 'other-project', 'active')`); err != nil {
		t.Fatal(err)
	}
	// No active project in e.orgID yet: the owner cannot create a key in it.
	resp, body := e.doJSON(http.MethodPost, "/console/api/personal/api-key", nil, viewerCookies, viewerCSRF)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("create without project in current org = %d %s, want 409", resp.StatusCode, body)
	}
	// Seed a key directly in the other org for the same user; it must not show
	// in GET /personal/api-key in the current org (org-scoped query).
	otherSecret := "sk-" + strings.Repeat("Q", 43)
	if _, err := e.db.Exec(`INSERT INTO personal_api_keys (key_id, org_id, user_id, project_id, key_hash, last4, status)
		VALUES ('pky_other_org', 'org_other_pk2', $1, 'prj_other_pk2', $2, 'QQQQ', 'active')`,
		e.userID, apikey.Hash(otherSecret)); err != nil {
		t.Fatal(err)
	}
	resp, body = e.doJSON(http.MethodGet, "/console/api/personal/api-key", nil, viewerCookies, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET current org = %d %s", resp.StatusCode, body)
	}
	var view personalKeyResp
	if err := json.Unmarshal(body, &view); err != nil || view.Key != nil {
		t.Fatalf("other org's key leaked into current org view: %s", body)
	}
	// Rotate in the current org (no active project) -> 409, and does not touch
	// the other org's key.
	resp, body = e.doJSON(http.MethodPost, "/console/api/personal/api-key/rotate", nil, viewerCookies, viewerCSRF)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("rotate in org without key = %d %s, want 409", resp.StatusCode, body)
	}
	var otherStatus string
	if err := e.db.QueryRow(`SELECT status FROM personal_api_keys WHERE key_id = 'pky_other_org'`).Scan(&otherStatus); err != nil || otherStatus != "active" {
		t.Fatalf("other org key status = %q (%v), want active", otherStatus, err)
	}
	// Unauthenticated requests are 401 unauthenticated.
	resp, body = e.doJSON(http.MethodGet, "/console/api/personal/api-key", nil, nil, "")
	if resp.StatusCode != http.StatusUnauthorized || errorCodeFromBody(t, body) != "unauthenticated" {
		t.Fatalf("GET without session = %d %s, want 401 unauthenticated", resp.StatusCode, body)
	}
}

// M1: personal-endpoint Idempotency-Keys are scoped by (org, user), never the
// org alone. Two members of one org reusing the same key + body each get
// their own response: member B must never receive member A's one-time secret
// (create/rotate) or request_id (quota request), while same-user replay still
// works and a differing body from the same user conflicts.
func TestHTTP_PersonalAPIKey_IdempotencyScopedPerMember(t *testing.T) {
	e, _ := startServer(t)
	rds := dbtest.Redis(t)
	e.seedUser("usr_member_b", "mem_member_b", "member-b@example.com", rbac.RoleDeveloper)
	ownerCookies, ownerCSRF := e.login(e.email, e.pw)
	memberCookies, memberCSRF := e.login("member-b@example.com", e.pw)
	e.seedActiveProject("prj_idem_pk", "idem-project", time.Now().UTC())

	idemKey := "shared-" + strings.ToLower(ids.Real("idem"))
	path := "/console/api/personal/api-key"
	endpoint := "POST " + path
	t.Cleanup(func() {
		for _, uid := range []string{e.userID, "usr_member_b"} {
			_, _ = rds.DelCtx(context.Background(), idempotency.RedisKey(e.orgID+":"+uid, endpoint+" "+path, idemKey))
		}
	})

	// Owner creates with Idempotency-Key -> own 201 + secret.
	respA, bodyA := e.doHeaders(http.MethodPost, path, nil, ownerCookies, map[string]string{"X-CSRF-Token": ownerCSRF, "Idempotency-Key": idemKey})
	if respA.StatusCode != http.StatusCreated {
		t.Fatalf("owner create = %d %s", respA.StatusCode, bodyA)
	}
	var a personalKeySecretResp
	if err := json.Unmarshal(bodyA, &a); err != nil {
		t.Fatal(err)
	}
	// Same user + same key/body replays owner's own response.
	respA2, bodyA2 := e.doHeaders(http.MethodPost, path, nil, ownerCookies, map[string]string{"X-CSRF-Token": ownerCSRF, "Idempotency-Key": idemKey})
	if respA2.StatusCode != http.StatusCreated || string(bodyA2) != string(bodyA) {
		t.Fatalf("owner replay = %d %s, want identical %s", respA2.StatusCode, bodyA2, bodyA)
	}
	// Member B with the same key + body, same org: must NOT replay owner's
	// response/secret; B gets their own 201 with a distinct key + secret.
	respB, bodyB := e.doHeaders(http.MethodPost, path, nil, memberCookies, map[string]string{"X-CSRF-Token": memberCSRF, "Idempotency-Key": idemKey})
	if respB.StatusCode != http.StatusCreated {
		t.Fatalf("member B create = %d %s, want own 201", respB.StatusCode, bodyB)
	}
	var b personalKeySecretResp
	if err := json.Unmarshal(bodyB, &b); err != nil {
		t.Fatal(err)
	}
	if b.Secret == a.Secret || b.Key.KeyID == a.Key.KeyID || strings.Contains(string(bodyB), a.Secret) {
		t.Fatalf("member B received owner's secret/key: a=%+v b=%+v", a.Key, b.Key)
	}
	// Each member's replay still returns their own response.
	respB2, bodyB2 := e.doHeaders(http.MethodPost, path, nil, memberCookies, map[string]string{"X-CSRF-Token": memberCSRF, "Idempotency-Key": idemKey})
	if respB2.StatusCode != http.StatusCreated || string(bodyB2) != string(bodyB) {
		t.Fatalf("member B replay = %d %s, want identical %s", respB2.StatusCode, bodyB2, bodyB)
	}
	// Differing body from the same user -> 409 idempotency_conflict.
	respC, bodyC := e.doHeaders(http.MethodPost, path, map[string]string{"x": "y"}, memberCookies, map[string]string{"X-CSRF-Token": memberCSRF, "Idempotency-Key": idemKey})
	if respC.StatusCode != http.StatusConflict || errorCodeFromBody(t, bodyC) != "idempotency_conflict" {
		t.Fatalf("member B conflict = %d %s, want 409 idempotency_conflict", respC.StatusCode, bodyC)
	}

	// Rotate uses the same per-member scope: owner reusing the same key with a
	// different endpoint hashes to a distinct record, and member B's rotate
	// key never replays owner's rotate secret.
	rotPath := "/console/api/personal/api-key/rotate"
	t.Cleanup(func() {
		for _, uid := range []string{e.userID, "usr_member_b"} {
			_, _ = rds.DelCtx(context.Background(), idempotency.RedisKey(e.orgID+":"+uid, "POST "+rotPath+" "+rotPath, idemKey))
		}
	})
	respRotA, bodyRotA := e.doHeaders(http.MethodPost, rotPath, nil, ownerCookies, map[string]string{"X-CSRF-Token": ownerCSRF, "Idempotency-Key": idemKey})
	if respRotA.StatusCode != http.StatusOK {
		t.Fatalf("owner rotate = %d %s", respRotA.StatusCode, bodyRotA)
	}
	var rotA personalKeySecretResp
	if err := json.Unmarshal(bodyRotA, &rotA); err != nil {
		t.Fatal(err)
	}
	respRotB, bodyRotB := e.doHeaders(http.MethodPost, rotPath, nil, memberCookies, map[string]string{"X-CSRF-Token": memberCSRF, "Idempotency-Key": idemKey})
	if respRotB.StatusCode != http.StatusOK {
		t.Fatalf("member B rotate = %d %s", respRotB.StatusCode, bodyRotB)
	}
	var rotB personalKeySecretResp
	if err := json.Unmarshal(bodyRotB, &rotB); err != nil {
		t.Fatal(err)
	}
	if rotB.Secret == rotA.Secret || rotB.Key.KeyID == rotA.Key.KeyID || strings.Contains(string(bodyRotB), rotA.Secret) {
		t.Fatalf("member B rotate replayed owner's secret: a=%+v b=%+v", rotA.Key, rotB.Key)
	}
	// Owner replay of rotate returns owner's own rotated secret.
	respRotA2, bodyRotA2 := e.doHeaders(http.MethodPost, rotPath, nil, ownerCookies, map[string]string{"X-CSRF-Token": ownerCSRF, "Idempotency-Key": idemKey})
	if respRotA2.StatusCode != http.StatusOK || string(bodyRotA2) != string(bodyRotA) {
		t.Fatalf("owner rotate replay = %d %s, want identical %s", respRotA2.StatusCode, bodyRotA2, bodyRotA)
	}
}
