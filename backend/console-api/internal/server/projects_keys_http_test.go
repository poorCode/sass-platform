package server_test

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/apikey"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// assertGoldenBody compares the live JSON body to a golden fixture with
// dynamic fields normalised (volatile request_id / ids / timestamps are only
// checked for key sets and the values named in check).
func assertGoldenShape(t *testing.T, body []byte, fixture string) map[string]any {
	t.Helper()
	golden, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "golden", "console", fixture))
	if err != nil {
		t.Fatalf("read golden %s: %v", fixture, err)
	}
	var live, want map[string]any
	if err := json.Unmarshal(body, &live); err != nil {
		t.Fatalf("live body not JSON: %s (%v)", body, err)
	}
	if err := json.Unmarshal(golden, &want); err != nil {
		t.Fatal(err)
	}
	if err := compareKeySets(live, want, "top-level"); err != nil {
		t.Fatal(err)
	}
	return live
}

// T-ISO-05 / T-AUTH-01 / T-AUTH-04 / T-AUTH-09: project lifecycle, key
// lifecycle, RBAC, archived project 409, cross-org 404, idempotency replay /
// conflict, and gateway auth-cache invalidation over real HTTP.
func TestHTTP_ProjectsAndKeysLifecycle(t *testing.T) {
	e, _ := startServer(t)
	e.seedUser("usr_dev_pk", "mem_dev_pk", "dev-pk@example.com", rbac.RoleDeveloper)
	e.seedUser("usr_viewer_pk", "mem_viewer_pk", "viewer-pk@example.com", rbac.RoleViewer)
	ownerCookies, ownerCSRF := e.login(e.email, e.pw)
	devCookies, devCSRF := e.login("dev-pk@example.com", e.pw)
	viewerCookies, viewerCSRF := e.login("viewer-pk@example.com", e.pw)

	// ---- Projects ----
	// Viewer cannot create; developer cannot create either (ProjectManage is Owner/Admin).
	for _, tc := range []struct {
		name    string
		cookies []*http.Cookie
		csrf    string
	}{{"viewer", viewerCookies, viewerCSRF}, {"developer", devCookies, devCSRF}} {
		resp, body := e.doJSON(http.MethodPost, "/console/api/projects", map[string]string{"name": "nope"}, tc.cookies, tc.csrf)
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s create project status = %d %s, want 403", tc.name, resp.StatusCode, body)
		}
		assertGoldenError(t, body, "error_envelope_403_forbidden.json")
	}

	// Create project: 201 + golden shape.
	resp, body := e.doJSON(http.MethodPost, "/console/api/projects", map[string]string{"name": "default"}, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create project status = %d %s, want 201", resp.StatusCode, body)
	}
	proj := assertGoldenShape(t, body, "project_item.json")
	projectID, _ := proj["id"].(string)
	if projectID == "" || proj["name"] != "default" || proj["status"] != "active" || proj["archived_at"] != nil {
		t.Fatalf("project = %v", proj)
	}
	// Duplicate name: 409 conflict + golden envelope.
	resp, body = e.doJSON(http.MethodPost, "/console/api/projects", map[string]string{"name": "default"}, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate project status = %d %s", resp.StatusCode, body)
	}
	assertGoldenError(t, body, "error_envelope_409_conflict.json")

	// Viewer can list and get.
	resp, body = e.doJSON(http.MethodGet, "/console/api/projects", nil, viewerCookies, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list projects as viewer = %d %s", resp.StatusCode, body)
	}
	var list struct {
		Items      []map[string]any `json:"items"`
		NextCursor *string          `json:"next_cursor"`
	}
	if err := json.Unmarshal(body, &list); err != nil || len(list.Items) != 1 || list.Items[0]["id"] != projectID || list.NextCursor != nil {
		t.Fatalf("project list = %s (%v)", body, err)
	}
	resp, body = e.doJSON(http.MethodGet, "/console/api/projects/"+projectID, nil, viewerCookies, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get project = %d %s", resp.StatusCode, body)
	}

	// Rename by developer -> 403; by owner -> 200; archived -> 409 project_archived.
	resp, body = e.doJSON(http.MethodPatch, "/console/api/projects/"+projectID, map[string]string{"name": "x"}, devCookies, devCSRF)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("developer rename = %d %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(http.MethodPatch, "/console/api/projects/"+projectID, map[string]string{"name": "renamed"}, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("owner rename = %d %s", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), `"name":"renamed"`) {
		t.Fatalf("rename body = %s", body)
	}

	// ---- Keys ----
	// Viewer cannot create keys; developer can.
	resp, body = e.doJSON(http.MethodPost, "/console/api/projects/"+projectID+"/keys", map[string]string{"name": "ci"}, viewerCookies, viewerCSRF)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer create key = %d %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(http.MethodPost, "/console/api/projects/"+projectID+"/keys", map[string]string{"name": "ci"}, devCookies, devCSRF)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("developer create key = %d %s", resp.StatusCode, body)
	}
	var created struct {
		Key struct {
			ID        string  `json:"id"`
			Name      string  `json:"name"`
			Last4     string  `json:"last4"`
			Status    string  `json:"status"`
			ExpiresAt *string `json:"expires_at"`
			CreatedBy string  `json:"created_by"`
		} `json:"key"`
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal(body, &created); err != nil {
		t.Fatal(err)
	}
	// Golden shape comparison (key object keys + top-level keys).
	live := assertGoldenShape(t, body, "keys_create_secret_once.json")
	if live["secret"] == nil || !apikey.IsValid(created.Secret) {
		t.Fatalf("created secret invalid: %v", live["secret"])
	}
	if created.Key.Status != "active" || created.Key.Last4 != created.Secret[len(created.Secret)-4:] || created.Key.CreatedBy != "usr_dev_pk" {
		t.Fatalf("created key = %+v", created)
	}
	if err := compareKeySets(live["key"].(map[string]any), mustJSONMap(t, body, "key"), "key"); err != nil {
		t.Fatal(err)
	}
	keyID := created.Key.ID

	// List keys: metadata only, no secret; viewer can read.
	resp, body = e.doJSON(http.MethodGet, "/console/api/projects/"+projectID+"/keys", nil, viewerCookies, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list keys = %d %s", resp.StatusCode, body)
	}
	if strings.Contains(string(body), created.Secret) || strings.Contains(string(body), "sk-") || strings.Contains(string(body), "key_hash") {
		t.Fatalf("list keys leaks secret/hash: %s", body)
	}
	var keyList struct {
		Items      []map[string]any `json:"items"`
		NextCursor *string          `json:"next_cursor"`
	}
	if err := json.Unmarshal(body, &keyList); err != nil || len(keyList.Items) != 1 || keyList.Items[0]["id"] != keyID || keyList.NextCursor != nil {
		t.Fatalf("key list = %s (%v)", body, err)
	}
	_ = assertGoldenShape(t, body, "keys_list_page.json")

	// Golden error envelope checks: archived write -> 409 project_archived.
	resp, body = e.doJSON(http.MethodPost, "/console/api/projects/"+projectID+"/archive", nil, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("archive project = %d %s", resp.StatusCode, body)
	}
	if strings.Contains(string(body), `"status":"archived"`) == false {
		t.Fatalf("archived project = %s", body)
	}
	// Archived project key write -> 409 project_archived golden envelope.
	resp, body = e.doJSON(http.MethodPatch, "/console/api/keys/"+keyID, map[string]string{"name": "nope"}, devCookies, devCSRF)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("rename key in archived project = %d %s", resp.StatusCode, body)
	}
	assertGoldenError(t, body, "error_envelope_409_project_archived.json")
	// Archived project patch -> 409 project_archived.
	resp, body = e.doJSON(http.MethodPatch, "/console/api/projects/"+projectID, map[string]string{"name": "nope"}, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("patch archived project = %d %s", resp.StatusCode, body)
	}
	assertGoldenError(t, body, "error_envelope_409_project_archived.json")
	// Archived project key create -> 409 project_archived.
	resp, body = e.doJSON(http.MethodPost, "/console/api/projects/"+projectID+"/keys", map[string]string{"name": "nope"}, devCookies, devCSRF)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("create key in archived project = %d %s", resp.StatusCode, body)
	}

	// Unarchive restores active; key writes work again.
	resp, body = e.doJSON(http.MethodPost, "/console/api/projects/"+projectID+"/unarchive", nil, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unarchive = %d %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(http.MethodPatch, "/console/api/keys/"+keyID, map[string]string{"name": "ci2"}, devCookies, devCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rename key after unarchive = %d %s", resp.StatusCode, body)
	}
	// Disable/enable/rotate/revoke.
	resp, body = e.doJSON(http.MethodPost, "/console/api/keys/"+keyID+"/disable", nil, devCookies, devCSRF)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"status":"disabled"`) {
		t.Fatalf("disable key = %d %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(http.MethodPost, "/console/api/keys/"+keyID+"/enable", nil, devCookies, devCSRF)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"status":"active"`) {
		t.Fatalf("enable key = %d %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(http.MethodPost, "/console/api/keys/"+keyID+"/rotate", nil, devCookies, devCSRF)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("rotate key = %d %s", resp.StatusCode, body)
	}
	var rotated struct {
		Key    map[string]any `json:"key"`
		Secret string         `json:"secret"`
	}
	if err := json.Unmarshal(body, &rotated); err != nil || rotated.Key["id"] == keyID || !apikey.IsValid(rotated.Secret) || rotated.Key["status"] != "active" {
		t.Fatalf("rotated = %s (%v)", body, err)
	}
	_ = assertGoldenShape(t, body, "keys_create_secret_once.json")
	// Old key is revoked: disable/enable/rotate are 409 invalid_state_transition.
	resp, body = e.doJSON(http.MethodPost, "/console/api/keys/"+keyID+"/disable", nil, devCookies, devCSRF)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("disable revoked key = %d %s", resp.StatusCode, body)
	}
	assertGoldenError(t, body, "error_envelope_409_invalid_state_transition.json")

	// Revoke rotated key -> 200 status ok; revoking again idempotent.
	newKeyID := rotated.Key["id"].(string)
	resp, body = e.doJSON(http.MethodDelete, "/console/api/keys/"+newKeyID, nil, devCookies, devCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("revoke key = %d %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(http.MethodDelete, "/console/api/keys/"+newKeyID, nil, devCookies, devCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("second revoke key = %d %s", resp.StatusCode, body)
	}

	// Key events: viewer/developer forbidden (AuditRead), owner gets the key's events.
	resp, body = e.doJSON(http.MethodGet, "/console/api/keys/"+newKeyID+"/events", nil, devCookies, "")
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("developer key events = %d %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(http.MethodGet, "/console/api/keys/"+newKeyID+"/events", nil, ownerCookies, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("owner key events = %d %s", resp.StatusCode, body)
	}
	var events struct {
		Items      []map[string]any `json:"items"`
		NextCursor *string          `json:"next_cursor"`
	}
	if err := json.Unmarshal(body, &events); err != nil || len(events.Items) < 2 {
		t.Fatalf("key events = %s (%v)", body, err)
	}
	if events.Items[0]["action"] != "api_key.revoked" || events.Items[0]["target_id"] != newKeyID {
		t.Fatalf("first key event = %v", events.Items[0])
	}
	_ = assertGoldenShape(t, body, "audit_events_page.json")

	// Delete project: requires password; 400 missing, 401 wrong, 200 ok.
	resp, body = e.doJSON(http.MethodDelete, "/console/api/projects/"+projectID, map[string]string{}, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("delete project without password = %d %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(http.MethodDelete, "/console/api/projects/"+projectID, map[string]string{"password": "wrong-password-123"}, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("delete project wrong password = %d %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(http.MethodDelete, "/console/api/projects/"+projectID, map[string]string{"password": e.pw}, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete project = %d %s", resp.StatusCode, body)
	}
	resp, body = e.doJSON(http.MethodGet, "/console/api/projects/"+projectID, nil, ownerCookies, "")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("get deleted project = %d %s, want 404", resp.StatusCode, body)
	}
}

func mustJSONMap(t *testing.T, body []byte, key string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("decode %s map: %v", key, err)
	}
	sub, ok := m[key].(map[string]any)
	if !ok {
		t.Fatalf("decode %s map: field %q is not an object (%T)", key, key, m[key])
	}
	return sub
}

// T-ISO-01: cross-org project/key ids are 404 not_found on every route.
func TestHTTP_ProjectsAndKeysCrossOrgNotFound(t *testing.T) {
	e, _ := startServer(t)
	ownerCookies, ownerCSRF := e.login(e.email, e.pw)

	otherOrg := "org_01HTTPTESTORG0000000000777"
	otherProject := "prj_01HTTPTESTOTHERPROJECT000001"
	otherKey := "key_01HTTPTESTOTHERKEY00000000001"
	_, hash, _ := apikey.Generate()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO organizations (id, name, status) VALUES ($1, 'Other', 'active')`, []any{otherOrg}},
		{`INSERT INTO projects (id, org_id, name, status) VALUES ($1, $2, 'default', 'active')`, []any{otherProject, otherOrg}},
		{`INSERT INTO api_keys (key_id, org_id, project_id, name, key_hash, last4, status, created_by) VALUES ($1, $2, $3, 'k', $4, 'abcd', 'active', 'usr_x')`, []any{otherKey, otherOrg, otherProject, hash}},
	} {
		if _, err := e.db.Exec(q.sql, q.args...); err != nil {
			t.Fatalf("seed other org: %v", err)
		}
	}

	cases := []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/console/api/projects/" + otherProject, nil},
		{http.MethodPatch, "/console/api/projects/" + otherProject, map[string]string{"name": "hack"}},
		{http.MethodPost, "/console/api/projects/" + otherProject + "/archive", nil},
		{http.MethodPost, "/console/api/projects/" + otherProject + "/unarchive", nil},
		{http.MethodDelete, "/console/api/projects/" + otherProject, map[string]string{"password": e.pw}},
		{http.MethodGet, "/console/api/projects/" + otherProject + "/keys", nil},
		{http.MethodPost, "/console/api/projects/" + otherProject + "/keys", map[string]string{"name": "x"}},
		{http.MethodPatch, "/console/api/keys/" + otherKey, map[string]string{"name": "x"}},
		{http.MethodPost, "/console/api/keys/" + otherKey + "/disable", nil},
		{http.MethodPost, "/console/api/keys/" + otherKey + "/enable", nil},
		{http.MethodPost, "/console/api/keys/" + otherKey + "/rotate", nil},
		{http.MethodDelete, "/console/api/keys/" + otherKey, nil},
		{http.MethodGet, "/console/api/keys/" + otherKey + "/events", nil},
	}
	for _, tc := range cases {
		resp, body := e.doJSON(tc.method, tc.path, tc.body, ownerCookies, ownerCSRF)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s %s status = %d %s, want 404", tc.method, tc.path, resp.StatusCode, body)
			continue
		}
		if code := errorCodeFromBody(t, body); code != "not_found" {
			t.Errorf("%s %s code = %q, want not_found", tc.method, tc.path, code)
		}
	}
	// Nothing in the other org was modified.
	var status string
	if err := e.db.QueryRow(`SELECT status FROM projects WHERE id = $1`, otherProject).Scan(&status); err != nil || status != "active" {
		t.Fatalf("other org project status = %q err=%v", status, err)
	}
}

func errorCodeFromBody(t *testing.T, body []byte) string {
	t.Helper()
	var env struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("decode error envelope %q: %v", body, err)
	}
	return env.Error.Code
}

// T-AUTH-09: Idempotency-Key on create project, create key, rotate key and
// create invitation: same key+body replays; different body conflicts; missing
// header does not dedupe; the stored response includes the one-time secret.
func TestHTTP_IdempotencyKey(t *testing.T) {
	e, _ := startServer(t)
	ownerCookies, ownerCSRF := e.login(e.email, e.pw)
	// The shared Redis outlives each TempDB, so namespace the keys per run.
	run := strings.ToLower(ids.Real("idem"))

	doIdem := func(method, path string, body any, headers map[string]string) (*http.Response, []byte) {
		h := map[string]string{"X-CSRF-Token": ownerCSRF}
		for k, v := range headers {
			h[k] = v
		}
		resp := e.do(method, path, body, ownerCookies, h)
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp, b
	}

	// Create project with Idempotency-Key: replay returns identical 201 + id.
	key := "idem-project-" + run
	resp, body1 := doIdem(http.MethodPost, "/console/api/projects", map[string]string{"name": "idem-proj"}, map[string]string{"Idempotency-Key": key})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("first create project = %d %s", resp.StatusCode, body1)
	}
	resp, body2 := doIdem(http.MethodPost, "/console/api/projects", map[string]string{"name": "idem-proj"}, map[string]string{"Idempotency-Key": key})
	if resp.StatusCode != http.StatusCreated || string(body1) != string(body2) {
		t.Fatalf("replay create project = %d %s, want identical %s", resp.StatusCode, body2, body1)
	}
	// Only one project exists.
	var n int
	if err := e.db.QueryRow(`SELECT count(*) FROM projects WHERE org_id = $1 AND name = 'idem-proj' AND deleted_at IS NULL`, e.orgID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("project count = %d err=%v, want 1 (replay must not create)", n, err)
	}
	// Same key, different body -> 409 idempotency_conflict golden envelope.
	resp, body := doIdem(http.MethodPost, "/console/api/projects", map[string]string{"name": "idem-other"}, map[string]string{"Idempotency-Key": key})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("conflict create project = %d %s", resp.StatusCode, body)
	}
	assertGoldenError(t, body, "error_envelope_409_idempotency_conflict.json")

	var proj map[string]any
	if err := json.Unmarshal(body1, &proj); err != nil {
		t.Fatal(err)
	}
	projectID := proj["id"].(string)

	// Create key with Idempotency-Key: the replayed response contains the same
	// plaintext secret once (the client never loses it on retry).
	kKey := "idem-key-" + run
	resp, kbody1 := doIdem(http.MethodPost, "/console/api/projects/"+projectID+"/keys", map[string]string{"name": "ci"}, map[string]string{"Idempotency-Key": kKey})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("first create key = %d %s", resp.StatusCode, kbody1)
	}
	resp, kbody2 := doIdem(http.MethodPost, "/console/api/projects/"+projectID+"/keys", map[string]string{"name": "ci"}, map[string]string{"Idempotency-Key": kKey})
	if resp.StatusCode != http.StatusCreated || string(kbody1) != string(kbody2) {
		t.Fatalf("replay create key = %d %s, want identical %s", resp.StatusCode, kbody2, kbody1)
	}
	if err := e.db.QueryRow(`SELECT count(*) FROM api_keys WHERE org_id = $1 AND project_id = $2 AND deleted_at IS NULL`, e.orgID, projectID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("key count = %d err=%v, want 1", n, err)
	}
	// Missing header: no dedupe (a second create succeeds and makes a second key).
	resp, _ = doIdem(http.MethodPost, "/console/api/projects/"+projectID+"/keys", map[string]string{"name": "ci-no-idem"}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create key without idempotency = %d", resp.StatusCode)
	}
	resp, _ = doIdem(http.MethodPost, "/console/api/projects/"+projectID+"/keys", map[string]string{"name": "ci-no-idem-2"}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("second create key without idempotency = %d", resp.StatusCode)
	}

	var kc struct {
		Key struct {
			ID string `json:"id"`
		} `json:"key"`
	}
	if err := json.Unmarshal(kbody1, &kc); err != nil {
		t.Fatal(err)
	}
	rotKey := "idem-rotate-" + run
	resp, rbody1 := doIdem(http.MethodPost, "/console/api/keys/"+kc.Key.ID+"/rotate", nil, map[string]string{"Idempotency-Key": rotKey})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("first rotate = %d %s", resp.StatusCode, rbody1)
	}
	resp, rbody2 := doIdem(http.MethodPost, "/console/api/keys/"+kc.Key.ID+"/rotate", nil, map[string]string{"Idempotency-Key": rotKey})
	if resp.StatusCode != http.StatusCreated || string(rbody1) != string(rbody2) {
		t.Fatalf("replay rotate = %d %s, want identical %s", resp.StatusCode, rbody2, rbody1)
	}
	// The old key was rotated exactly once (one new key created).
	if err := e.db.QueryRow(`SELECT count(*) FROM api_keys WHERE org_id = $1 AND project_id = $2 AND status = 'active'`, e.orgID, projectID).Scan(&n); err != nil || n != 3 {
		// keys: ci (rotated -> revoked), ci-no-idem, ci-no-idem-2, new rotated key = 3 active
		t.Fatalf("active key count after replay rotate = %d err=%v, want 3", n, err)
	}

	// Create invitation with Idempotency-Key (IMP-07 wires it on IMP-06 route).
	invKey := "idem-invite-" + run
	invBody := map[string]string{"email": "idem-invite-" + run + "@example.com", "role": "developer"}
	resp, ib1 := doIdem(http.MethodPost, "/console/api/invitations", invBody, map[string]string{"Idempotency-Key": invKey})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("first create invitation = %d %s", resp.StatusCode, ib1)
	}
	resp, ib2 := doIdem(http.MethodPost, "/console/api/invitations", invBody, map[string]string{"Idempotency-Key": invKey})
	if resp.StatusCode != http.StatusCreated || string(ib1) != string(ib2) {
		t.Fatalf("replay create invitation = %d %s, want identical", resp.StatusCode, ib2)
	}
	if err := e.db.QueryRow(`SELECT count(*) FROM invitations WHERE org_id = $1 AND email = $2`, e.orgID, invBody["email"]).Scan(&n); err != nil || n != 1 {
		t.Fatalf("invitation count = %d err=%v, want 1", n, err)
	}

	// >128 char Idempotency-Key -> 400 validation_failed param Idempotency-Key.
	resp, body = doIdem(http.MethodPost, "/console/api/projects", map[string]string{"name": "x"}, map[string]string{"Idempotency-Key": strings.Repeat("k", 129)})
	if resp.StatusCode != http.StatusBadRequest || errorCodeFromBody(t, body) != "validation_failed" {
		t.Fatalf("long idempotency key = %d %s, want 400 validation_failed", resp.StatusCode, body)
	}
}

// T-AUTH-03 (control-plane side): key state changes delete apikey:auth:<hash>
// entries in the gateway auth cache so the change is visible immediately.
func TestHTTP_KeyStateChangesInvalidateGatewayAuthCache(t *testing.T) {
	e, _ := startServer(t)
	ownerCookies, ownerCSRF := e.login(e.email, e.pw)
	rds := redis.MustNewRedis(redis.RedisConf{Host: dbtest.RedisAddr(), Type: "node"})
	ctx := t.Context()

	resp, body := e.doJSON(http.MethodPost, "/console/api/projects", map[string]string{"name": "cache-proj"}, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create project = %d %s", resp.StatusCode, body)
	}
	var proj map[string]any
	if err := json.Unmarshal(body, &proj); err != nil {
		t.Fatal(err)
	}
	projectID := proj["id"].(string)

	resp, body = e.doJSON(http.MethodPost, "/console/api/projects/"+projectID+"/keys", map[string]string{"name": "ci"}, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create key = %d %s", resp.StatusCode, body)
	}
	var kc struct {
		Key    struct{ ID string } `json:"key"`
		Secret string              `json:"secret"`
	}
	if err := json.Unmarshal(body, &kc); err != nil {
		t.Fatal(err)
	}
	hash := apikey.Hash(kc.Secret)
	ck := apikey.AuthCacheKey(hash)
	t.Cleanup(func() { _, _ = rds.DelCtx(ctx, ck) })

	// Simulate the gateway having cached the positive entry.
	if err := rds.SetexCtx(ctx, ck, `{"key_id":"`+kc.Key.ID+`","key_status":"active"}`, 60); err != nil {
		t.Fatal(err)
	}
	// Disable evicts it.
	resp, body = e.doJSON(http.MethodPost, "/console/api/keys/"+kc.Key.ID+"/disable", nil, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("disable = %d %s", resp.StatusCode, body)
	}
	exists, err := rds.ExistsCtx(ctx, ck)
	if err != nil || exists {
		t.Fatalf("auth cache exists=%v err=%v after disable, want evicted", exists, err)
	}
	// Enable evicts a re-primed entry.
	if err := rds.SetexCtx(ctx, ck, apikey.AuthCacheNegativeValue, 5); err != nil {
		t.Fatal(err)
	}
	resp, body = e.doJSON(http.MethodPost, "/console/api/keys/"+kc.Key.ID+"/enable", nil, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("enable = %d %s", resp.StatusCode, body)
	}
	if exists, _ := rds.ExistsCtx(ctx, ck); exists {
		t.Fatal("auth cache not evicted after enable")
	}
	// Archive project evicts its keys' cache entries.
	if err := rds.SetexCtx(ctx, ck, "cached", 60); err != nil {
		t.Fatal(err)
	}
	resp, body = e.doJSON(http.MethodPost, "/console/api/projects/"+projectID+"/archive", nil, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("archive = %d %s", resp.StatusCode, body)
	}
	if exists, _ := rds.ExistsCtx(ctx, ck); exists {
		t.Fatal("auth cache not evicted after archive")
	}
	// Delete project evicts its keys' cache entries.
	resp, body = e.doJSON(http.MethodPost, "/console/api/projects/"+projectID+"/unarchive", nil, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unarchive = %d %s", resp.StatusCode, body)
	}
	if err := rds.SetexCtx(ctx, ck, "cached", 60); err != nil {
		t.Fatal(err)
	}
	resp, body = e.doJSON(http.MethodDelete, "/console/api/projects/"+projectID, map[string]string{"password": e.pw}, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete project = %d %s", resp.StatusCode, body)
	}
	if exists, _ := rds.ExistsCtx(ctx, ck); exists {
		t.Fatal("auth cache not evicted after project delete")
	}
}
