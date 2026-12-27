package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/idempotency"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
)

// quotaRequestItem mirrors the personal Quota Request response
// (POST /personal/quota-requests, GET /personal/quota-requests,
// POST /personal/quota-requests/:id/cancel).
type quotaRequestItem struct {
	RequestID        string  `json:"request_id"`
	RequestedPTMicro int64   `json:"requested_pt_micro"`
	Reason           string  `json:"reason"`
	Status           string  `json:"status"`
	DecisionNote     *string `json:"decision_note"`
	DecidedAt        *string `json:"decided_at"`
	CreatedAt        string  `json:"created_at"`
	UpdatedAt        string  `json:"updated_at"`
}

type quotaRequestListResp struct {
	Items      []quotaRequestItem `json:"items"`
	NextCursor *string            `json:"next_cursor"`
}

// adminQuotaRequestItem mirrors the Owner/Admin list and decide responses
// (GET /quota-requests, POST /quota-requests/:id/approve|reject).
type adminQuotaRequestItem struct {
	RequestID        string  `json:"request_id"`
	UserID           string  `json:"user_id"`
	Email            string  `json:"email"`
	RequestedPTMicro int64   `json:"requested_pt_micro"`
	Reason           string  `json:"reason"`
	Status           string  `json:"status"`
	DecisionNote     *string `json:"decision_note"`
	DecidedBy        *string `json:"decided_by"`
	DecidedAt        *string `json:"decided_at"`
	CreatedAt        string  `json:"created_at"`
	UpdatedAt        string  `json:"updated_at"`
}

type adminQuotaRequestListResp struct {
	Items      []adminQuotaRequestItem `json:"items"`
	NextCursor *string                 `json:"next_cursor"`
}

func (e *env) postRaw(method, path, rawBody string, cookies []*http.Cookie, headers map[string]string) (*http.Response, []byte) {
	e.t.Helper()
	req, err := http.NewRequest(method, e.base+path, strings.NewReader(rawBody))
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	for _, c := range cookies {
		req.AddCookie(c)
	}
	merged := map[string]string{"Origin": siteOrigin}
	for k, v := range headers {
		merged[k] = v
	}
	for k, v := range merged {
		req.Header.Set(k, v)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatal(err)
	}
	return resp, b
}

// assertValidationFailed asserts a 400 validation_failed envelope with param.
func assertValidationFailed(t *testing.T, resp *http.Response, body []byte, param string) {
	t.Helper()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d %s, want 400 validation_failed param %s", resp.StatusCode, body, param)
	}
	var env struct {
		Error struct {
			Code  string  `json:"code"`
			Param *string `json:"param"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("decode envelope %s: %v", body, err)
	}
	if env.Error.Code != "validation_failed" || env.Error.Param == nil || *env.Error.Param != param {
		t.Fatalf("envelope = %s, want validation_failed param %s", body, param)
	}
}

// T-PQ-06 (request part): viewer submits a Quota Request (201, qtr_ + ULID,
// status pending, audited quota_request.create), a second pending is 409
// conflict, field validation is 400 validation_failed (requested_pt_micro /
// reason), the caller lists only their own requests cursor-paginated
// newest-first, cancels their own pending (200 cancelled), cancel of a
// non-pending request is 409 conflict, another user's / cross-org / unknown
// request id is 404 not_found, Idempotency-Key replays the original 201
// without creating a second row, and CSRF / unauthenticated rules hold.
func TestHTTP_QuotaRequests_PersonalCreateListCancelAndIdempotency(t *testing.T) {
	e, _ := startServer(t)
	e.seedUser("usr_dev_qr", "mem_dev_qr", "dev-qr@example.com", rbac.RoleDeveloper)
	e.seedUser("usr_viewer_qr", "mem_viewer_qr", "viewer-qr@example.com", rbac.RoleViewer)
	ownerCookies, ownerCSRF := e.login(e.email, e.pw)
	devCookies, devCSRF := e.login("dev-qr@example.com", e.pw)
	viewerCookies, viewerCSRF := e.login("viewer-qr@example.com", e.pw)

	// Another org with its own user and a request id that must stay invisible.
	if _, err := e.db.Exec(`INSERT INTO organizations (id, name) VALUES ('org_other_qr', 'Other')`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO users (user_id, email, password_hash) VALUES ('usr_other_qr', 'other-qr@example.com', 'x')`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO memberships (mem_id, user_id, org_id, role) VALUES ('mem_other_qr', 'usr_other_qr', 'org_other_qr', 'owner')`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO quota_requests (request_id, org_id, user_id, requested_pt_micro, reason)
		VALUES ('qtr_other_org', 'org_other_qr', 'usr_other_qr', 500000000, 'other org')`); err != nil {
		t.Fatal(err)
	}

	// --- 1. Validation: requested_pt_micro must be an integer > 0; reason is
	// 1..500 characters after trimming.
	for _, tc := range []struct {
		name  string
		body  string
		param string
	}{
		{"missing amount", `{"reason":"more budget"}`, "requested_pt_micro"},
		{"null amount", `{"requested_pt_micro":null,"reason":"more"}`, "requested_pt_micro"},
		{"zero amount", `{"requested_pt_micro":0,"reason":"more"}`, "requested_pt_micro"},
		{"negative amount", `{"requested_pt_micro":-5,"reason":"more"}`, "requested_pt_micro"},
		{"float amount", `{"requested_pt_micro":12.5,"reason":"more"}`, "requested_pt_micro"},
		{"string amount", `{"requested_pt_micro":"300","reason":"more"}`, "requested_pt_micro"},
		{"overflow amount", `{"requested_pt_micro":9223372036854775808,"reason":"more"}`, "requested_pt_micro"},
		{"missing reason", `{"requested_pt_micro":300000000}`, "reason"},
		{"empty reason", `{"requested_pt_micro":300000000,"reason":""}`, "reason"},
		{"blank reason", `{"requested_pt_micro":300000000,"reason":"   "}`, "reason"},
		{"long reason", fmt.Sprintf(`{"requested_pt_micro":300000000,"reason":%q}`, strings.Repeat("理", 501)), "reason"},
		{"non-string reason", `{"requested_pt_micro":300000000,"reason":123}`, "reason"},
	} {
		resp, body := e.postRaw(http.MethodPost, "/console/api/personal/quota-requests", tc.body, viewerCookies,
			map[string]string{"X-CSRF-Token": viewerCSRF})
		t.Run(tc.name, func(t *testing.T) {
			assertValidationFailed(t, resp, body, tc.param)
		})
	}
	// No row was created by any invalid submission.
	var n int
	if err := e.db.QueryRow(`SELECT count(*) FROM quota_requests WHERE org_id = $1`, e.orgID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("quota_requests rows after invalid writes = %d (%v), want 0", n, err)
	}

	// --- 2. Viewer (any active role) submits a request: 201 with the created
	// item, pending, qtr_ + ULID, reason trimmed.
	resp, body := e.doJSON(http.MethodPost, "/console/api/personal/quota-requests",
		map[string]any{"requested_pt_micro": 300_000_000, "reason": "  need more budget for batch jobs  "}, viewerCookies, viewerCSRF)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("viewer create quota request = %d %s, want 201", resp.StatusCode, body)
	}
	var created quotaRequestItem
	if err := json.Unmarshal(body, &created); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(created.RequestID, "qtr_") || len(created.RequestID) != len("qtr_")+26 {
		t.Fatalf("request_id = %q, want qtr_ + 26-char ULID", created.RequestID)
	}
	if created.RequestedPTMicro != 300_000_000 || created.Reason != "need more budget for batch jobs" ||
		created.Status != "pending" || created.DecisionNote != nil || created.DecidedAt != nil ||
		created.CreatedAt == "" || created.UpdatedAt == "" {
		t.Fatalf("created request = %+v", created)
	}

	// A second pending request from the same member -> 409 conflict.
	resp, body = e.doJSON(http.MethodPost, "/console/api/personal/quota-requests",
		map[string]any{"requested_pt_micro": 400_000_000, "reason": "again"}, viewerCookies, viewerCSRF)
	if resp.StatusCode != http.StatusConflict || errorCodeFromBody(t, body) != "conflict" {
		t.Fatalf("second pending = %d %s, want 409 conflict", resp.StatusCode, body)
	}

	// Another member (developer) may still submit their own request.
	resp, body = e.doJSON(http.MethodPost, "/console/api/personal/quota-requests",
		map[string]any{"requested_pt_micro": 250_000_000, "reason": "dev needs more"}, devCookies, devCSRF)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("dev create quota request = %d %s, want 201", resp.StatusCode, body)
	}
	var devCreated quotaRequestItem
	if err := json.Unmarshal(body, &devCreated); err != nil {
		t.Fatal(err)
	}

	// --- 3. Idempotency-Key: same key + same body replays the original 201
	// (identical request_id, no second row); same key + different body 409
	// idempotency_conflict. Use a fresh member (owner) since viewer already has
	// a pending request.
	run := strings.ToLower(ids.Real("qridem"))
	idemKey := "qtr-idem-" + run
	idemPath := "/console/api/personal/quota-requests"
	doIdem := func(cookies []*http.Cookie, csrf, rawBody, key string) (*http.Response, []byte) {
		return e.postRaw(http.MethodPost, idemPath, rawBody, cookies,
			map[string]string{"X-CSRF-Token": csrf, "Idempotency-Key": key})
	}
	idemBody := `{"requested_pt_micro":350000000,"reason":"owner asks"}`
	resp, body1 := doIdem(ownerCookies, ownerCSRF, idemBody, idemKey)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("first idempotent create = %d %s", resp.StatusCode, body1)
	}
	resp, body2 := doIdem(ownerCookies, ownerCSRF, idemBody, idemKey)
	if resp.StatusCode != http.StatusCreated || string(body1) != string(body2) {
		t.Fatalf("replay idempotent create = %d %s, want identical %s", resp.StatusCode, body2, body1)
	}
	if err := e.db.QueryRow(`SELECT count(*) FROM quota_requests WHERE org_id = $1 AND user_id = $2`, e.orgID, e.userID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("owner quota_requests after idempotent replay = %d (%v), want 1", n, err)
	}
	resp, body = doIdem(ownerCookies, ownerCSRF, `{"requested_pt_micro":999000000,"reason":"different"}`, idemKey)
	if resp.StatusCode != http.StatusConflict || errorCodeFromBody(t, body) != "idempotency_conflict" {
		t.Fatalf("idempotency conflict = %d %s, want 409 idempotency_conflict", resp.StatusCode, body)
	}
	// Clean up the shared-Redis idempotency record for this run.
	t.Cleanup(func() {
		rk := idempotency.RedisKey(e.orgID, "POST /console/api/personal/quota-requests "+idemPath, idemKey)
		_, _ = dbtest.Redis(t).DelCtx(context.Background(), rk)
	})

	// --- 4. GET /personal/quota-requests: only the caller's own requests, all
	// statuses, created_at DESC, cursor-paginated (limit 1 -> next_cursor).
	resp, body = e.doJSON(http.MethodGet, "/console/api/personal/quota-requests?limit=1", nil, viewerCookies, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("viewer list = %d %s", resp.StatusCode, body)
	}
	var page quotaRequestListResp
	if err := json.Unmarshal(body, &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].RequestID != created.RequestID || page.NextCursor != nil {
		t.Fatalf("viewer list page = %+v, want only the viewer's request", page)
	}
	// Developer sees only their own request, never the viewer's.
	resp, body = e.doJSON(http.MethodGet, "/console/api/personal/quota-requests", nil, devCookies, "")
	if err := json.Unmarshal(body, &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].RequestID != devCreated.RequestID {
		t.Fatalf("dev list = %+v, want only dev's own request", page.Items)
	}
	// Pagination: owner has 1 request; insert 2 more historical (decided)
	// rows so the owner's history spans 3 rows in created_at DESC order.
	now := time.Now().UTC()
	for i, st := range []string{"rejected", "approved"} {
		if _, err := e.db.Exec(`INSERT INTO quota_requests
			(request_id, org_id, user_id, requested_pt_micro, reason, status, decided_by, decided_at, created_at, updated_at)
			VALUES ($1, $2, $3, 100000000, 'old', $4, 'usr_other', $5, $5, $5)`,
			fmt.Sprintf("qtr_hist_%d_%s", i, run), e.orgID, e.userID, st, now.Add(-time.Duration(i+1)*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	resp, body = e.doJSON(http.MethodGet, "/console/api/personal/quota-requests?limit=2", nil, ownerCookies, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("owner list page 1 = %d %s", resp.StatusCode, body)
	}
	if err := json.Unmarshal(body, &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 2 || page.NextCursor == nil || page.Items[0].Status != "pending" {
		t.Fatalf("owner list page 1 = %+v, want 2 items + next_cursor", page)
	}
	// created_at DESC: the first page is newest first.
	firstAt, _ := time.Parse(time.RFC3339, page.Items[0].CreatedAt)
	secondAt, _ := time.Parse(time.RFC3339, page.Items[1].CreatedAt)
	if firstAt.Before(secondAt) {
		t.Fatalf("owner history not created_at DESC: %s then %s", page.Items[0].CreatedAt, page.Items[1].CreatedAt)
	}
	resp, body = e.doJSON(http.MethodGet, "/console/api/personal/quota-requests?limit=2&cursor="+*page.NextCursor, nil, ownerCookies, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("owner list page 2 = %d %s", resp.StatusCode, body)
	}
	var page2 quotaRequestListResp
	if err := json.Unmarshal(body, &page2); err != nil {
		t.Fatal(err)
	}
	if len(page2.Items) != 1 || page2.NextCursor != nil {
		t.Fatalf("owner list page 2 = %+v, want 1 item and no next cursor", page2)
	}
	// Invalid cursor/limit -> 400 validation_failed.
	resp, body = e.doJSON(http.MethodGet, "/console/api/personal/quota-requests?cursor=bad", nil, ownerCookies, "")
	assertValidationFailed(t, resp, body, "cursor")
	resp, body = e.doJSON(http.MethodGet, "/console/api/personal/quota-requests?limit=101", nil, ownerCookies, "")
	assertValidationFailed(t, resp, body, "limit")

	// --- 5. Cancel: only the caller's own pending request; non-pending ->
	// 409 conflict; another user's, cross-org or unknown -> 404 not_found.
	// Developer cannot cancel the viewer's request (404, no existence leak).
	resp, body = e.doJSON(http.MethodPost, "/console/api/personal/quota-requests/"+created.RequestID+"/cancel", nil, devCookies, devCSRF)
	if resp.StatusCode != http.StatusNotFound || errorCodeFromBody(t, body) != "not_found" {
		t.Fatalf("dev cancel viewer request = %d %s, want 404 not_found", resp.StatusCode, body)
	}
	// Viewer cannot cancel the cross-org request -> 404 not_found.
	resp, body = e.doJSON(http.MethodPost, "/console/api/personal/quota-requests/qtr_other_org/cancel", nil, viewerCookies, viewerCSRF)
	if resp.StatusCode != http.StatusNotFound || errorCodeFromBody(t, body) != "not_found" {
		t.Fatalf("cross-org cancel = %d %s, want 404 not_found", resp.StatusCode, body)
	}
	resp, body = e.doJSON(http.MethodPost, "/console/api/personal/quota-requests/qtr_does_not_exist/cancel", nil, viewerCookies, viewerCSRF)
	if resp.StatusCode != http.StatusNotFound || errorCodeFromBody(t, body) != "not_found" {
		t.Fatalf("unknown cancel = %d %s, want 404 not_found", resp.StatusCode, body)
	}
	// Cancel without CSRF -> 403 csrf_failed.
	resp, body = e.doJSON(http.MethodPost, "/console/api/personal/quota-requests/"+created.RequestID+"/cancel", nil, viewerCookies, "")
	if resp.StatusCode != http.StatusForbidden || errorCodeFromBody(t, body) != "csrf_failed" {
		t.Fatalf("cancel without CSRF = %d %s, want 403 csrf_failed", resp.StatusCode, body)
	}
	// Viewer cancels their own pending request: 200 cancelled with decided_at.
	resp, body = e.doJSON(http.MethodPost, "/console/api/personal/quota-requests/"+created.RequestID+"/cancel", nil, viewerCookies, viewerCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("viewer cancel = %d %s, want 200", resp.StatusCode, body)
	}
	var cancelled quotaRequestItem
	if err := json.Unmarshal(body, &cancelled); err != nil {
		t.Fatal(err)
	}
	if cancelled.RequestID != created.RequestID || cancelled.Status != "cancelled" || cancelled.DecidedAt == nil ||
		cancelled.UpdatedAt == "" || cancelled.RequestedPTMicro != 300_000_000 {
		t.Fatalf("cancelled = %+v", cancelled)
	}
	// Cancelling the now-cancelled request again -> 409 conflict.
	resp, body = e.doJSON(http.MethodPost, "/console/api/personal/quota-requests/"+created.RequestID+"/cancel", nil, viewerCookies, viewerCSRF)
	if resp.StatusCode != http.StatusConflict || errorCodeFromBody(t, body) != "conflict" {
		t.Fatalf("cancel non-pending = %d %s, want 409 conflict", resp.StatusCode, body)
	}
	// After cancelling, the viewer may submit a new pending request.
	resp, body = e.doJSON(http.MethodPost, "/console/api/personal/quota-requests",
		map[string]any{"requested_pt_micro": 500_000_000, "reason": "try again"}, viewerCookies, viewerCSRF)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("resubmit after cancel = %d %s, want 201", resp.StatusCode, body)
	}
	var resubmitted quotaRequestItem
	if err := json.Unmarshal(body, &resubmitted); err != nil {
		t.Fatal(err)
	}

	// --- 6. Unauthenticated -> 401; audit rows for create + cancel exist with
	// whitelisted keys only.
	resp, body = e.doJSON(http.MethodGet, "/console/api/personal/quota-requests", nil, nil, "")
	if resp.StatusCode != http.StatusUnauthorized || errorCodeFromBody(t, body) != "unauthenticated" {
		t.Fatalf("unauthenticated list = %d %s, want 401", resp.StatusCode, body)
	}
	resp, body = e.doJSON(http.MethodPost, "/console/api/personal/quota-requests",
		map[string]any{"requested_pt_micro": 100, "reason": "x"}, nil, "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated create = %d %s, want 401", resp.StatusCode, body)
	}

	rows, err := e.db.Query(`SELECT action, actor, target_type, target_id, coalesce(before::text, ''), coalesce(after::text, '')
		FROM audit_events WHERE org_id = $1 AND action LIKE 'quota_request.%' ORDER BY created_at ASC, event_id ASC`, e.orgID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type auditRow struct{ action, actor, targetType, targetID, before, after string }
	var audits []auditRow
	for rows.Next() {
		var r auditRow
		if err := rows.Scan(&r.action, &r.actor, &r.targetType, &r.targetID, &r.before, &r.after); err != nil {
			t.Fatal(err)
		}
		audits = append(audits, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	// creates: viewer, dev, owner, viewer resubmit = 4; cancel: 1.
	actions := map[string]int{}
	for _, a := range audits {
		actions[a.action]++
		if a.targetType != "quota_request" {
			t.Errorf("audit target_type = %q, want quota_request", a.targetType)
		}
		if a.action == "quota_request.create" && !strings.Contains(a.after, "need more budget for batch jobs") &&
			!strings.Contains(a.after, "dev needs more") && !strings.Contains(a.after, "owner asks") && !strings.Contains(a.after, "try again") {
			t.Errorf("create audit after missing reason summary: %s", a.after)
		}
	}
	if actions["quota_request.create"] != 4 || actions["quota_request.cancel"] != 1 {
		t.Fatalf("audit actions = %v, want 4 create + 1 cancel", actions)
	}
	for _, a := range audits {
		var before, after map[string]any
		if a.before != "" {
			if err := json.Unmarshal([]byte(a.before), &before); err != nil {
				t.Fatal(err)
			}
		}
		if a.after != "" {
			if err := json.Unmarshal([]byte(a.after), &after); err != nil {
				t.Fatal(err)
			}
		}
		for k := range before {
			if k != "requested_pt_micro" && k != "status" && k != "reason" && k != "monthly_pt_micro" && k != "source" && k != "note" {
				t.Errorf("%s before has non-whitelisted key %q: %v", a.action, k, before)
			}
		}
		for k := range after {
			if k != "requested_pt_micro" && k != "status" && k != "reason" && k != "monthly_pt_micro" && k != "source" && k != "note" {
				t.Errorf("%s after has non-whitelisted key %q: %v", a.action, k, after)
			}
		}
		if a.action == "quota_request.create" && a.before != "" {
			t.Errorf("create audit before = %s, want empty", a.before)
		}
		if a.action == "quota_request.create" && (after["status"] != "pending" || after["requested_pt_micro"] == nil) {
			t.Errorf("create audit after = %v", after)
		}
	}
	// Cancel audit: status pending → cancelled, same target.
	var cancelAudit *auditRow
	for i := range audits {
		if audits[i].action == "quota_request.cancel" {
			cancelAudit = &audits[i]
		}
	}
	if cancelAudit == nil || cancelAudit.actor != "usr_viewer_qr" || cancelAudit.targetID != created.RequestID {
		t.Fatalf("cancel audit = %+v", cancelAudit)
	}
	var cancelAfter map[string]any
	if err := json.Unmarshal([]byte(cancelAudit.after), &cancelAfter); err != nil {
		t.Fatal(err)
	}
	if cancelAfter["status"] != "cancelled" || cancelAfter["requested_pt_micro"] != float64(300_000_000) {
		t.Fatalf("cancel audit after = %v", cancelAfter)
	}
	// The resubmitted request is a new pending row (distinct from the
	// cancelled one) visible in the viewer's own list.
	if resubmitted.RequestID == created.RequestID || resubmitted.Status != "pending" || resubmitted.RequestedPTMicro != 500_000_000 {
		t.Fatalf("resubmitted = %+v", resubmitted)
	}
	resp, body = e.doJSON(http.MethodGet, "/console/api/personal/quota-requests", nil, viewerCookies, "")
	if err := json.Unmarshal(body, &page); err != nil {
		t.Fatal(err)
	}
	statuses := map[string]string{}
	for _, it := range page.Items {
		statuses[it.RequestID] = it.Status
	}
	if statuses[created.RequestID] != "cancelled" || statuses[resubmitted.RequestID] != "pending" || len(page.Items) != 2 {
		t.Fatalf("viewer history after resubmit = %+v, want cancelled + pending", page.Items)
	}
}

// T-PQ-07 (approval part): GET /quota-requests (Owner/Admin only) status
// filter (default pending; approved/rejected/cancelled/all) + created_at DESC
// cursor pagination + applicant email/user_id; approve sets the member's
// Personal Quota to the requested value in one transaction, writes the
// quota_request.approve audit (before/after whitelisted) and after commit
// deletes the member's quota config cache key so the new quota is effective
// immediately; reject keeps the quota, stores the optional note, and audits
// quota_request.reject; self approve/reject is 403 forbidden; non-pending is
// 409 conflict; cross-org / missing is 404 not_found; Developer/Viewer get
// 403 forbidden on every /quota-requests endpoint.
func TestHTTP_QuotaRequests_AdminListApproveReject(t *testing.T) {
	e, _ := startServer(t)
	rds := dbtest.Redis(t)
	ctx := context.Background()
	e.seedUser("usr_admin_qra", "mem_admin_qra", "admin-qra@example.com", rbac.RoleAdmin)
	e.seedUser("usr_dev_qra", "mem_dev_qra", "dev-qra@example.com", rbac.RoleDeveloper)
	e.seedUser("usr_dev_qra2", "mem_dev_qra2", "dev2-qra@example.com", rbac.RoleDeveloper)
	e.seedUser("usr_viewer_qra", "mem_viewer_qra", "viewer-qra@example.com", rbac.RoleViewer)
	ownerCookies, ownerCSRF := e.login(e.email, e.pw)
	adminCookies, adminCSRF := e.login("admin-qra@example.com", e.pw)
	devCookies, devCSRF := e.login("dev-qra@example.com", e.pw)
	viewerCookies, viewerCSRF := e.login("viewer-qra@example.com", e.pw)

	// Another org's request, never visible to this org's Owner/Admin.
	if _, err := e.db.Exec(`INSERT INTO organizations (id, name) VALUES ('org_other_qra', 'Other')`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO users (user_id, email, password_hash) VALUES ('usr_other_qra', 'other-qra@example.com', 'x')`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO memberships (mem_id, user_id, org_id, role) VALUES ('mem_other_qra', 'usr_other_qra', 'org_other_qra', 'owner')`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO quota_requests (request_id, org_id, user_id, requested_pt_micro, reason)
		VALUES ('qtr_other_org_a', 'org_other_qra', 'usr_other_qra', 500000000, 'other org')`); err != nil {
		t.Fatal(err)
	}

	// Dev submits a pending request (300 pt).
	resp, body := e.doJSON(http.MethodPost, "/console/api/personal/quota-requests",
		map[string]any{"requested_pt_micro": 300_000_000, "reason": "batch jobs"}, devCookies, devCSRF)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("dev create = %d %s", resp.StatusCode, body)
	}
	var devReq quotaRequestItem
	if err := json.Unmarshal(body, &devReq); err != nil {
		t.Fatal(err)
	}
	// Viewer submits a pending request that will be rejected with a note.
	resp, body = e.doJSON(http.MethodPost, "/console/api/personal/quota-requests",
		map[string]any{"requested_pt_micro": 250_000_000, "reason": "viewer more calls"}, viewerCookies, viewerCSRF)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("viewer create = %d %s", resp.StatusCode, body)
	}
	var dev2Req quotaRequestItem
	if err := json.Unmarshal(body, &dev2Req); err != nil {
		t.Fatal(err)
	}
	// Owner submits their own pending request: visible to Admin but cannot be
	// approved/rejected by the Owner themself.
	resp, body = e.doJSON(http.MethodPost, "/console/api/personal/quota-requests",
		map[string]any{"requested_pt_micro": 500_000_000, "reason": "owner asks"}, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("owner create = %d %s", resp.StatusCode, body)
	}
	var ownerReq quotaRequestItem
	if err := json.Unmarshal(body, &ownerReq); err != nil {
		t.Fatal(err)
	}

	// Seed historical decided rows (older timestamps) to test status filters
	// and pagination order: one approved 2h ago by admin, one rejected 3h ago.
	base := time.Now().UTC()
	for _, r := range []struct {
		id     string
		userID string
		status string
		note   string
		at     time.Time
	}{
		{"qtr_hist_app", "usr_dev_qra", "approved", "", base.Add(-2 * time.Hour)},
		{"qtr_hist_rej", "usr_dev_qra", "rejected", "not now", base.Add(-3 * time.Hour)},
	} {
		if _, err := e.db.Exec(`INSERT INTO quota_requests
			(request_id, org_id, user_id, requested_pt_micro, reason, status, decided_by, decided_at, decision_note, created_at, updated_at)
			VALUES ($1, $2, $3, 150000000, 'old', $4, 'usr_admin_qra', $5, NULLIF($6, ''), $5, $5)`,
			r.id, e.orgID, r.userID, r.status, r.at, r.note); err != nil {
			t.Fatal(err)
		}
	}

	// --- 1. RBAC: Developer/Viewer cannot access the Owner/Admin endpoints.
	for _, tc := range []struct {
		name    string
		cookies []*http.Cookie
		csrf    string
	}{
		{"developer", devCookies, devCSRF},
		{"viewer", viewerCookies, viewerCSRF},
	} {
		for _, req := range []struct {
			method, path string
			body         any
		}{
			{http.MethodGet, "/console/api/quota-requests", nil},
			{http.MethodPost, "/console/api/quota-requests/" + devReq.RequestID + "/approve", nil},
			{http.MethodPost, "/console/api/quota-requests/" + devReq.RequestID + "/reject", map[string]string{"note": "no"}},
		} {
			resp, body := e.doJSON(req.method, req.path, req.body, tc.cookies, tc.csrf)
			if resp.StatusCode != http.StatusForbidden || errorCodeFromBody(t, body) != "forbidden" {
				t.Errorf("%s %s %s = %d %s, want 403 forbidden", tc.name, req.method, req.path, resp.StatusCode, body)
			}
		}
	}
	// CSRF on decide endpoints.
	resp, body = e.doJSON(http.MethodPost, "/console/api/quota-requests/"+devReq.RequestID+"/approve", nil, adminCookies, "")
	if resp.StatusCode != http.StatusForbidden || errorCodeFromBody(t, body) != "csrf_failed" {
		t.Fatalf("approve without CSRF = %d %s, want 403 csrf_failed", resp.StatusCode, body)
	}
	resp, body = e.doJSON(http.MethodPost, "/console/api/quota-requests/"+devReq.RequestID+"/reject", map[string]string{"note": "x"}, adminCookies, "")
	if resp.StatusCode != http.StatusForbidden || errorCodeFromBody(t, body) != "csrf_failed" {
		t.Fatalf("reject without CSRF = %d %s, want 403 csrf_failed", resp.StatusCode, body)
	}

	// --- 2. GET /quota-requests: default status=pending; includes applicant
	// user_id + email; created_at DESC; cursor pagination; all roles filter.
	resp, body = e.doJSON(http.MethodGet, "/console/api/quota-requests", nil, adminCookies, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin list pending = %d %s", resp.StatusCode, body)
	}
	var pendingList adminQuotaRequestListResp
	if err := json.Unmarshal(body, &pendingList); err != nil {
		t.Fatal(err)
	}
	if len(pendingList.Items) != 3 {
		t.Fatalf("pending list = %+v, want 3 pending (owner, dev, viewer)", pendingList.Items)
	}
	byID := map[string]adminQuotaRequestItem{}
	for _, it := range pendingList.Items {
		byID[it.RequestID] = it
		if it.Status != "pending" || it.DecidedBy != nil || it.DecidedAt != nil {
			t.Errorf("pending item = %+v", it)
		}
	}
	if it, ok := byID[devReq.RequestID]; !ok || it.UserID != "usr_dev_qra" || it.Email != "dev-qra@example.com" ||
		it.RequestedPTMicro != 300_000_000 || it.Reason != "batch jobs" {
		t.Fatalf("pending dev item = %+v (ok=%v)", it, ok)
	}
	for i := 1; i < len(pendingList.Items); i++ {
		prev, _ := time.Parse(time.RFC3339, pendingList.Items[i-1].CreatedAt)
		cur, _ := time.Parse(time.RFC3339, pendingList.Items[i].CreatedAt)
		if prev.Before(cur) {
			t.Errorf("pending list not created_at DESC: %s before %s", pendingList.Items[i-1].CreatedAt, pendingList.Items[i].CreatedAt)
		}
	}
	// Pagination limit 1.
	resp, body = e.doJSON(http.MethodGet, "/console/api/quota-requests?limit=1", nil, adminCookies, "")
	var page adminQuotaRequestListResp
	if err := json.Unmarshal(body, &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.NextCursor == nil {
		t.Fatalf("limit=1 page = %+v, want 1 item + next_cursor", page)
	}
	resp, body = e.doJSON(http.MethodGet, "/console/api/quota-requests?limit=1&cursor="+*page.NextCursor, nil, adminCookies, "")
	var page2 adminQuotaRequestListResp
	if err := json.Unmarshal(body, &page2); err != nil {
		t.Fatal(err)
	}
	if len(page2.Items) != 1 || page2.Items[0].RequestID == page.Items[0].RequestID || page2.NextCursor == nil {
		t.Fatalf("limit=1 page 2 = %+v", page2)
	}
	// Status filters: approved / rejected / cancelled / all.
	for _, tc := range []struct {
		status string
		want   map[string]bool
	}{
		{"approved", map[string]bool{"qtr_hist_app": true}},
		{"rejected", map[string]bool{"qtr_hist_rej": true}},
		{"cancelled", map[string]bool{}},
		{"all", map[string]bool{devReq.RequestID: true, "qtr_hist_app": true, "qtr_hist_rej": true, ownerReq.RequestID: true}},
	} {
		resp, body := e.doJSON(http.MethodGet, "/console/api/quota-requests?status="+tc.status, nil, adminCookies, "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status=%s list = %d %s", tc.status, resp.StatusCode, body)
		}
		var l adminQuotaRequestListResp
		if err := json.Unmarshal(body, &l); err != nil {
			t.Fatal(err)
		}
		got := map[string]bool{}
		for _, it := range l.Items {
			got[it.RequestID] = true
			if it.Status != tc.status && tc.status != "all" {
				t.Errorf("status=%s returned item status %s", tc.status, it.Status)
			}
			if it.RequestID == "qtr_other_org_a" {
				t.Errorf("cross-org request leaked in status=%s list", tc.status)
			}
		}
		for id := range tc.want {
			if !got[id] {
				t.Errorf("status=%s missing %s (got %v)", tc.status, id, got)
			}
		}
		if tc.status != "all" && len(got) != len(tc.want) {
			t.Errorf("status=%s items = %v, want %v", tc.status, got, tc.want)
		}
	}
	// Invalid status -> 400 validation_failed param status.
	resp, body = e.doJSON(http.MethodGet, "/console/api/quota-requests?status=open", nil, adminCookies, "")
	assertValidationFailed(t, resp, body, "status")
	// Invalid cursor/limit -> 400 validation_failed.
	resp, body = e.doJSON(http.MethodGet, "/console/api/quota-requests?cursor=bad", nil, adminCookies, "")
	assertValidationFailed(t, resp, body, "cursor")
	resp, body = e.doJSON(http.MethodGet, "/console/api/quota-requests?limit=0&cursor=bad", nil, adminCookies, "")
	assertValidationFailed(t, resp, body, "cursor")
	resp, body = e.doJSON(http.MethodGet, "/console/api/quota-requests?limit=101", nil, adminCookies, "")
	assertValidationFailed(t, resp, body, "limit")

	// --- 3. Self approve / self reject: 403 forbidden (Owner cannot decide
	// their own request; an Admin cannot decide an Owner's request either? The
	// rule is only "cannot approve/reject own request": Admin (usr_admin_qra)
	// is not the owner so admin may decide the owner's request; the owner
	// self-approve is forbidden).
	resp, body = e.doJSON(http.MethodPost, "/console/api/quota-requests/"+ownerReq.RequestID+"/approve", nil, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusForbidden || errorCodeFromBody(t, body) != "forbidden" {
		t.Fatalf("self approve = %d %s, want 403 forbidden", resp.StatusCode, body)
	}
	resp, body = e.doJSON(http.MethodPost, "/console/api/quota-requests/"+ownerReq.RequestID+"/reject", map[string]string{"note": "self"}, ownerCookies, ownerCSRF)
	if resp.StatusCode != http.StatusForbidden || errorCodeFromBody(t, body) != "forbidden" {
		t.Fatalf("self reject = %d %s, want 403 forbidden", resp.StatusCode, body)
	}
	// Cross-org / unknown request ids -> 404 not_found on approve and reject.
	for _, path := range []string{
		"/console/api/quota-requests/qtr_other_org_a/approve",
		"/console/api/quota-requests/qtr_missing/approve",
		"/console/api/quota-requests/qtr_other_org_a/reject",
		"/console/api/quota-requests/qtr_missing/reject",
	} {
		resp, body := e.doJSON(http.MethodPost, path, map[string]string{"note": "x"}, adminCookies, adminCSRF)
		if resp.StatusCode != http.StatusNotFound || errorCodeFromBody(t, body) != "not_found" {
			t.Errorf("POST %s = %d %s, want 404 not_found", path, resp.StatusCode, body)
		}
	}

	// --- 4. Approve the developer's 300 pt request as Admin: 200 approved;
	// personal_quotas row set to 300 pt (updated_by = admin); the member's
	// config cache key is deleted after commit (other member's stays); audit
	// quota_request.approve records before {monthly_pt_micro: 200 pt default,
	// source: default, requested_pt_micro: 300 pt, status: pending, reason} and
	// after {monthly_pt_micro: 300 pt, source: set, requested_pt_micro: 300 pt,
	// status: approved, reason}.
	devCacheKey := ratelimit.PersonalQuotaCacheKey(e.orgID, "usr_dev_qra")
	otherCacheKey := ratelimit.PersonalQuotaCacheKey(e.orgID, "usr_dev_qra2")
	for _, k := range []string{devCacheKey, otherCacheKey} {
		if err := rds.SetexCtx(ctx, k, "200000000", 60); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = rds.DelCtx(ctx, devCacheKey)
		_, _ = rds.DelCtx(ctx, otherCacheKey)
	})
	// Seed an explicit 0 quota first for the developer so before reflects a
	// set quota (source set), then approve to 300 pt. Use dev_qra2's quota? No:
	// keep dev at default (source default) to assert the default-before path;
	// set dev_qra2 to 50 pt to prove its row and cache stay untouched.
	if _, err := e.db.Exec(`INSERT INTO personal_quotas (org_id, user_id, monthly_pt_micro, updated_by)
		VALUES ($1, 'usr_dev_qra2', 50000000, 'usr_admin_qra')`, e.orgID); err != nil {
		t.Fatal(err)
	}

	resp, body = e.doJSON(http.MethodPost, "/console/api/quota-requests/"+devReq.RequestID+"/approve", nil, adminCookies, adminCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin approve = %d %s, want 200", resp.StatusCode, body)
	}
	var approved adminQuotaRequestItem
	if err := json.Unmarshal(body, &approved); err != nil {
		t.Fatal(err)
	}
	if approved.RequestID != devReq.RequestID || approved.Status != "approved" || approved.DecidedBy == nil ||
		*approved.DecidedBy != "usr_admin_qra" || approved.DecidedAt == nil || approved.Email != "dev-qra@example.com" ||
		approved.UserID != "usr_dev_qra" {
		t.Fatalf("approved item = %+v", approved)
	}
	var monthly int64
	var updatedBy string
	if err := e.db.QueryRow(`SELECT monthly_pt_micro, updated_by FROM personal_quotas WHERE org_id = $1 AND user_id = 'usr_dev_qra'`, e.orgID).
		Scan(&monthly, &updatedBy); err != nil {
		t.Fatalf("read approved personal_quotas: %v", err)
	}
	if monthly != 300_000_000 || updatedBy != "usr_admin_qra" {
		t.Fatalf("approved quota = %d updated_by %q, want 300000000 / usr_admin_qra", monthly, updatedBy)
	}
	if exists, err := rds.ExistsCtx(ctx, devCacheKey); err != nil || exists {
		t.Fatalf("approved member's quota config cache key survived (exists=%v err=%v)", exists, err)
	}
	if exists, err := rds.ExistsCtx(ctx, otherCacheKey); err != nil || !exists {
		t.Fatalf("unrelated member's quota config cache key deleted (exists=%v err=%v)", exists, err)
	}
	// Approving the now-approved request again -> 409 conflict (non-pending).
	resp, body = e.doJSON(http.MethodPost, "/console/api/quota-requests/"+devReq.RequestID+"/approve", nil, adminCookies, adminCSRF)
	if resp.StatusCode != http.StatusConflict || errorCodeFromBody(t, body) != "conflict" {
		t.Fatalf("re-approve non-pending = %d %s, want 409 conflict", resp.StatusCode, body)
	}
	// The developer sees the new effective quota immediately via
	// GET /personal/quota (source set, 300 pt).
	resp, body = e.doJSON(http.MethodGet, "/console/api/personal/quota", nil, devCookies, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("dev GET personal quota = %d %s", resp.StatusCode, body)
	}
	var quota personalQuotaResp
	if err := json.Unmarshal(body, &quota); err != nil {
		t.Fatal(err)
	}
	if quota.MonthlyPTMicro != 300_000_000 || quota.Source != "set" {
		t.Fatalf("dev quota after approve = %+v, want 300pt set", quota)
	}
	// The approved request can no longer be cancelled by the member: 409.
	resp, body = e.doJSON(http.MethodPost, "/console/api/personal/quota-requests/"+devReq.RequestID+"/cancel", nil, devCookies, devCSRF)
	if resp.StatusCode != http.StatusConflict || errorCodeFromBody(t, body) != "conflict" {
		t.Fatalf("cancel approved request = %d %s, want 409 conflict", resp.StatusCode, body)
	}

	// --- 5. Reject the viewer's request with a note: 200 rejected, note
	// stored, quota unchanged (no personal_quotas row), audit
	// quota_request.reject. Reject with note > 500 chars -> 400 param note.
	longNote := strings.Repeat("拒", 501)
	resp, body = e.doJSON(http.MethodPost, "/console/api/quota-requests/"+dev2Req.RequestID+"/reject", map[string]string{"note": longNote}, adminCookies, adminCSRF)
	assertValidationFailed(t, resp, body, "note")
	// Reject of a pending request by the owner? Use admin for viewer's request.
	resp, body = e.doJSON(http.MethodPost, "/console/api/quota-requests/"+dev2Req.RequestID+"/reject",
		map[string]string{"note": "  use non-budget models first  "}, adminCookies, adminCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin reject = %d %s, want 200", resp.StatusCode, body)
	}
	var rejected adminQuotaRequestItem
	if err := json.Unmarshal(body, &rejected); err != nil {
		t.Fatal(err)
	}
	if rejected.Status != "rejected" || rejected.DecisionNote == nil || *rejected.DecisionNote != "use non-budget models first" ||
		rejected.DecidedBy == nil || *rejected.DecidedBy != "usr_admin_qra" || rejected.DecidedAt == nil {
		t.Fatalf("rejected item = %+v", rejected)
	}
	var viewerQuotaRows int
	if err := e.db.QueryRow(`SELECT count(*) FROM personal_quotas WHERE org_id = $1 AND user_id = 'usr_viewer_qra'`, e.orgID).Scan(&viewerQuotaRows); err != nil || viewerQuotaRows != 0 {
		t.Fatalf("personal_quotas row created by reject = %d (%v), want 0", viewerQuotaRows, err)
	}
	resp, body = e.doJSON(http.MethodGet, "/console/api/personal/quota", nil, viewerCookies, "")
	var viewerQuota personalQuotaResp
	if err := json.Unmarshal(body, &viewerQuota); err != nil || viewerQuota.MonthlyPTMicro != 200_000_000 || viewerQuota.Source != "default" {
		t.Fatalf("viewer quota after reject = %+v (%v), want default 200pt", viewerQuota, err)
	}
	// Reject again -> 409 conflict. Reject without body/note is allowed for a
	// pending request (owner's request rejected by admin) and leaves
	// decision_note null.
	resp, body = e.doJSON(http.MethodPost, "/console/api/quota-requests/"+dev2Req.RequestID+"/reject", map[string]string{"note": "again"}, adminCookies, adminCSRF)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("re-reject non-pending = %d %s, want 409", resp.StatusCode, body)
	}
	resp, body = e.doJSON(http.MethodPost, "/console/api/quota-requests/"+ownerReq.RequestID+"/reject", nil, adminCookies, adminCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reject without note = %d %s, want 200", resp.StatusCode, body)
	}
	var rejectedNoNote adminQuotaRequestItem
	if err := json.Unmarshal(body, &rejectedNoNote); err != nil {
		t.Fatal(err)
	}
	if rejectedNoNote.Status != "rejected" || rejectedNoNote.DecisionNote != nil || rejectedNoNote.DecidedAt == nil {
		t.Fatalf("rejected without note = %+v", rejectedNoNote)
	}

	// --- 6. Audit: quota_request.approve + quota_request.reject with only
	// whitelisted keys.
	rows, err := e.db.Query(`SELECT action, actor, target_type, target_id, coalesce(before::text, ''), coalesce(after::text, '')
		FROM audit_events WHERE org_id = $1 AND action IN ('quota_request.approve', 'quota_request.reject')
		ORDER BY created_at ASC, event_id ASC`, e.orgID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type auditRow struct{ action, actor, targetType, targetID, before, after string }
	var audits []auditRow
	for rows.Next() {
		var r auditRow
		if err := rows.Scan(&r.action, &r.actor, &r.targetType, &r.targetID, &r.before, &r.after); err != nil {
			t.Fatal(err)
		}
		audits = append(audits, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	// 1 approve + 2 rejects (one with note, one without).
	if len(audits) != 3 {
		t.Fatalf("decide audit rows = %d (%+v), want 3", len(audits), audits)
	}
	var approveAudit, rejectAudit, rejectNoNoteAudit *auditRow
	for i := range audits {
		a := audits[i]
		if a.targetType != "quota_request" {
			t.Errorf("audit target_type = %q, want quota_request", a.targetType)
		}
		if a.actor != "usr_admin_qra" {
			t.Errorf("audit actor = %q, want usr_admin_qra", a.actor)
		}
	}
	for i := range audits {
		if audits[i].targetID == devReq.RequestID {
			approveAudit = &audits[i]
		}
		if audits[i].targetID == dev2Req.RequestID {
			rejectAudit = &audits[i]
		}
		if audits[i].targetID == ownerReq.RequestID {
			rejectNoNoteAudit = &audits[i]
		}
	}
	if approveAudit == nil || rejectAudit == nil || rejectNoNoteAudit == nil {
		t.Fatalf("missing decide audits: %+v", audits)
	}
	var appBefore, appAfter map[string]any
	if err := json.Unmarshal([]byte(approveAudit.before), &appBefore); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(approveAudit.after), &appAfter); err != nil {
		t.Fatal(err)
	}
	if appBefore["monthly_pt_micro"] != float64(200_000_000) || appBefore["source"] != "default" ||
		appBefore["requested_pt_micro"] != float64(300_000_000) || appBefore["status"] != "pending" ||
		appBefore["reason"] != "batch jobs" {
		t.Fatalf("approve audit before = %v", appBefore)
	}
	if appAfter["monthly_pt_micro"] != float64(300_000_000) || appAfter["source"] != "set" ||
		appAfter["requested_pt_micro"] != float64(300_000_000) || appAfter["status"] != "approved" {
		t.Fatalf("approve audit after = %v", appAfter)
	}
	for k := range appBefore {
		if k != "monthly_pt_micro" && k != "source" && k != "requested_pt_micro" && k != "status" && k != "reason" && k != "note" {
			t.Errorf("approve audit before non-whitelisted key %q", k)
		}
	}
	for k := range appAfter {
		if k != "monthly_pt_micro" && k != "source" && k != "requested_pt_micro" && k != "status" && k != "reason" && k != "note" {
			t.Errorf("approve audit after non-whitelisted key %q", k)
		}
	}
	var rejAfter map[string]any
	if err := json.Unmarshal([]byte(rejectAudit.after), &rejAfter); err != nil {
		t.Fatal(err)
	}
	if rejAfter["status"] != "rejected" || rejAfter["requested_pt_micro"] != float64(250_000_000) ||
		rejAfter["reason"] != "viewer more calls" || rejAfter["note"] != "use non-budget models first" {
		t.Fatalf("reject audit after = %v", rejAfter)
	}
	if _, hasQuota := rejAfter["monthly_pt_micro"]; hasQuota {
		t.Errorf("reject audit must not carry monthly_pt_micro: %v", rejAfter)
	}
	for k := range rejAfter {
		if k != "requested_pt_micro" && k != "status" && k != "reason" && k != "note" {
			t.Errorf("reject audit after non-whitelisted key %q", k)
		}
	}
	var noNoteAfter map[string]any
	if err := json.Unmarshal([]byte(rejectNoNoteAudit.after), &noNoteAfter); err != nil {
		t.Fatal(err)
	}
	if _, hasNote := noNoteAfter["note"]; hasNote {
		t.Errorf("reject without note wrote a note key: %v", noNoteAfter)
	}
}

// T-PQ-07: GET /members carries pending_quota_request {request_id,
// requested_pt_micro, created_at} for Owner/Admin only, and only for members
// who currently have a pending Quota Request; Developer/Viewer responses omit
// the field entirely (not null).
func TestHTTP_ListMembers_PendingQuotaRequestOwnerAdminOnly(t *testing.T) {
	e, _ := startServer(t)
	e.seedUser("usr_admin_pqr", "mem_admin_pqr", "admin-pqr@example.com", rbac.RoleAdmin)
	e.seedUser("usr_dev_pqr", "mem_dev_pqr", "dev-pqr@example.com", rbac.RoleDeveloper)
	e.seedUser("usr_viewer_pqr", "mem_viewer_pqr", "viewer-pqr@example.com", rbac.RoleViewer)
	ownerCookies, _ := e.login(e.email, e.pw)
	adminCookies, _ := e.login("admin-pqr@example.com", e.pw)
	devCookies, _ := e.login("dev-pqr@example.com", e.pw)
	viewerCookies, _ := e.login("viewer-pqr@example.com", e.pw)

	// Dev has a pending request; viewer has a rejected (historical) one only.
	createdAt := time.Now().UTC().Add(-30 * time.Minute).Truncate(time.Second)
	if _, err := e.db.Exec(`INSERT INTO quota_requests (request_id, org_id, user_id, requested_pt_micro, reason, created_at, updated_at)
		VALUES ('qtr_pending_dev', $1, 'usr_dev_pqr', 300000000, 'more', $2, $2)`, e.orgID, createdAt); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO quota_requests (request_id, org_id, user_id, requested_pt_micro, reason, status, decided_by, decided_at)
		VALUES ('qtr_rejected_viewer', $1, 'usr_viewer_pqr', 250000000, 'old', 'rejected', 'usr_admin_pqr', now())`, e.orgID); err != nil {
		t.Fatal(err)
	}

	fetch := func(cookies []*http.Cookie) map[string]map[string]json.RawMessage {
		t.Helper()
		resp, body := e.doJSON(http.MethodGet, "/console/api/members", nil, cookies, "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /members = %d %s", resp.StatusCode, body)
		}
		var lr struct {
			Items []map[string]json.RawMessage `json:"items"`
		}
		if err := json.Unmarshal(body, &lr); err != nil {
			t.Fatal(err)
		}
		byEmail := map[string]map[string]json.RawMessage{}
		for _, item := range lr.Items {
			var email string
			if err := json.Unmarshal(item["email"], &email); err != nil {
				t.Fatal(err)
			}
			byEmail[email] = item
		}
		return byEmail
	}

	type pendingSummary struct {
		RequestID        string `json:"request_id"`
		RequestedPTMicro int64  `json:"requested_pt_micro"`
		CreatedAt        string `json:"created_at"`
	}
	for _, tc := range []struct {
		name    string
		cookies []*http.Cookie
	}{
		{"owner", ownerCookies},
		{"admin", adminCookies},
	} {
		members := fetch(tc.cookies)
		raw, ok := members["dev-pqr@example.com"]["pending_quota_request"]
		if !ok {
			t.Fatalf("%s: dev missing pending_quota_request", tc.name)
		}
		var summary pendingSummary
		if err := json.Unmarshal(raw, &summary); err != nil {
			t.Fatal(err)
		}
		if summary.RequestID != "qtr_pending_dev" || summary.RequestedPTMicro != 300_000_000 ||
			summary.CreatedAt != createdAt.Format(time.RFC3339) {
			t.Fatalf("%s: dev pending_quota_request = %+v, want qtr_pending_dev / 300pt / %s",
				tc.name, summary, createdAt.Format(time.RFC3339))
		}
		// Viewer has no pending request (only a rejected one) -> omitted.
		if raw, ok := members["viewer-pqr@example.com"]["pending_quota_request"]; ok {
			t.Errorf("%s: viewer response includes pending_quota_request = %s, want omitted", tc.name, raw)
		}
		if raw, ok := members[e.email]["pending_quota_request"]; ok {
			t.Errorf("%s: owner response includes pending_quota_request = %s, want omitted", tc.name, raw)
		}
	}
	for _, tc := range []struct {
		name    string
		cookies []*http.Cookie
	}{
		{"developer", devCookies},
		{"viewer", viewerCookies},
	} {
		members := fetch(tc.cookies)
		for email, item := range members {
			if raw, ok := item["pending_quota_request"]; ok {
				t.Errorf("%s: %s response includes pending_quota_request = %s, want omitted", tc.name, email, raw)
			}
		}
	}
}

// M1: personal quota-request Idempotency-Keys are scoped by (org, user): two
// members of the same org reusing the same key + body each create their own
// request (never replaying the other's request_id), while same-user replay and
// same-user conflict keep working.
func TestHTTP_QuotaRequests_IdempotencyScopedPerMember(t *testing.T) {
	e, _ := startServer(t)
	rds := dbtest.Redis(t)
	e.seedUser("usr_qri_dev", "mem_qri_dev", "qri-dev@example.com", rbac.RoleDeveloper)
	ownerCookies, ownerCSRF := e.login(e.email, e.pw)
	devCookies, devCSRF := e.login("qri-dev@example.com", e.pw)

	path := "/console/api/personal/quota-requests"
	endpoint := "POST " + path
	idemKey := "shared-" + strings.ToLower(ids.Real("qridem"))
	body := `{"requested_pt_micro":350000000,"reason":"same body"}`
	post := func(cookies []*http.Cookie, csrf, raw string) (*http.Response, []byte) {
		return e.postRaw(http.MethodPost, path, raw, cookies,
			map[string]string{"X-CSRF-Token": csrf, "Idempotency-Key": idemKey})
	}
	t.Cleanup(func() {
		for _, uid := range []string{e.userID, "usr_qri_dev"} {
			_, _ = rds.DelCtx(context.Background(), idempotency.RedisKey(e.orgID+":"+uid, endpoint+" "+path, idemKey))
		}
	})

	// Owner creates -> own request_id.
	respA, bodyA := post(ownerCookies, ownerCSRF, body)
	if respA.StatusCode != http.StatusCreated {
		t.Fatalf("owner create = %d %s", respA.StatusCode, bodyA)
	}
	var a quotaRequestItem
	if err := json.Unmarshal(bodyA, &a); err != nil {
		t.Fatal(err)
	}
	// Same-user replay -> identical response.
	respA2, bodyA2 := post(ownerCookies, ownerCSRF, body)
	if respA2.StatusCode != http.StatusCreated || string(bodyA2) != string(bodyA) {
		t.Fatalf("owner replay = %d %s, want identical %s", respA2.StatusCode, bodyA2, bodyA)
	}
	// Developer with same key + same body in the same org: gets their own 201
	// with their own request_id, never owner's.
	respB, bodyB := post(devCookies, devCSRF, body)
	if respB.StatusCode != http.StatusCreated {
		t.Fatalf("dev create = %d %s, want own 201", respB.StatusCode, bodyB)
	}
	var b quotaRequestItem
	if err := json.Unmarshal(bodyB, &b); err != nil {
		t.Fatal(err)
	}
	if b.RequestID == a.RequestID || b.RequestID == "" || strings.Contains(string(bodyB), a.RequestID) {
		t.Fatalf("dev received owner's request_id: a=%s b=%s", a.RequestID, b.RequestID)
	}
	// Dev replay returns dev's own response.
	respB2, bodyB2 := post(devCookies, devCSRF, body)
	if respB2.StatusCode != http.StatusCreated || string(bodyB2) != string(bodyB) {
		t.Fatalf("dev replay = %d %s, want identical %s", respB2.StatusCode, bodyB2, bodyB)
	}
	// Same user, differing body -> 409 idempotency_conflict.
	respC, bodyC := post(devCookies, devCSRF, `{"requested_pt_micro":999000000,"reason":"different"}`)
	if respC.StatusCode != http.StatusConflict || errorCodeFromBody(t, bodyC) != "idempotency_conflict" {
		t.Fatalf("dev conflict = %d %s, want 409 idempotency_conflict", respC.StatusCode, bodyC)
	}
	// Two rows, one per member.
	var n int
	if err := e.db.QueryRow(`SELECT count(*) FROM quota_requests WHERE org_id = $1 AND user_id IN ($2, 'usr_qri_dev')`, e.orgID, e.userID).Scan(&n); err != nil || n != 2 {
		t.Fatalf("quota_requests rows = %d (%v), want 2", n, err)
	}
}
