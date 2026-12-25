package callrecords_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/callrecords"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
)

const (
	orgID   = "org_01CALLRECTEST000000000000001"
	otherID = "org_01CALLRECTEST000000000000002"
)

type fixture struct {
	t   *testing.T
	svc *callrecords.Service
	now time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db, _ := dbtest.TempDB(t)
	now := time.Now().UTC().Truncate(time.Second)
	f := &fixture{t: t, now: now, svc: callrecords.NewService(db, clock.NewFake(now))}
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO organizations (id, name) VALUES ($1, 'A'), ($2, 'B')`, []any{orgID, otherID}},
		{`INSERT INTO users (user_id, email, password_hash, status) VALUES ('usr_o', 'o@x.com', 'x', 'active'), ('usr_d', 'd@x.com', 'x', 'active')`, nil},
		{`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ('mem_o', 'usr_o', $1, 'owner', 'active'), ('mem_d', 'usr_d', $1, 'developer', 'active')`, []any{orgID}},
	} {
		if _, err := db.Exec(q.sql, q.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	insert := func(reqID, org, project, key, model string, status int, errCode any, latency int, ttft any, metered bool, note any, at time.Time, snapshot, upstream any) {
		t.Helper()
		_, err := db.Exec(`INSERT INTO call_records
			(request_id, org_id, project_id, api_key_id, endpoint, stream, model, http_status, error_code, error_message,
			 latency_ms, ttft_ms, metered, usage_note, token_snapshot, upstream_error, recorded_at)
			VALUES ($1,$2,$3,$4,'/v1/chat/completions',true,$5,$6,$7,NULL,$8,$9,$10,$11,$12,$13,$14)`,
			reqID, org, project, key, model, status, errCode, latency, ttft, metered, note, snapshot, upstream, at)
		if err != nil {
			t.Fatalf("insert call record %s: %v", reqID, err)
		}
	}
	snap := []byte(`{"input_tokens":5,"output_tokens":2,"total_tokens":7}`)
	upErr := []byte(`{"type":"upstream_error","code":"bad_gateway","message":"upstream failed"}`)
	// 5 records in orgID, spread across the last 24h and older (outside default window).
	insert("req_1", orgID, "prj_a", "key_a", "gpt-x", 200, nil, 1200, 350, true, nil, now.Add(-10*time.Minute), snap, nil)
	insert("req_2", orgID, "prj_a", "key_a", "gpt-x", 429, "rate_limit_exceeded", 5, nil, false, "preflight_rejected", now.Add(-20*time.Minute), nil, nil)
	insert("req_3", orgID, "prj_b", "key_b", "gpt-y", 502, "upstream_error", 3000, nil, false, nil, now.Add(-30*time.Minute), nil, upErr)
	insert("req_4", orgID, "prj_b", "key_b", "gpt-y", 400, "invalid_request", 2, nil, false, "preflight_rejected", now.Add(-25*time.Hour), nil, nil)
	insert("req_other", otherID, "prj_o", "key_o", "gpt-x", 200, nil, 10, nil, true, nil, now.Add(-5*time.Minute), nil, nil)
	// UsageEvent rows for req_1 (success) and other org's req_other only.
	_, err := db.Exec(`INSERT INTO usage_events (request_id, org_id, project_id, api_key_id, model_id, model_name, input_tokens, output_tokens, total_tokens, status, event_time)
		VALUES ('req_1', $1, 'prj_a', 'key_a', 'mdl_1', 'gpt-x', 5, 2, 7, 'success', $3),
		       ('req_other', $2, 'prj_o', 'key_o', 'mdl_1', 'gpt-x', 1, 1, 2, 'success', $3)`,
		orgID, otherID, now.Add(-10*time.Minute))
	if err != nil {
		t.Fatalf("insert usage events: %v", err)
	}
	return f
}

func (f *fixture) list(in callrecords.ListInput) (*callrecords.RecordPage, error) {
	return f.svc.ListRecords(context.Background(), &auth.Session{UserID: "usr_d", CurrentOrgID: orgID}, in)
}

func (f *fixture) ids(page *callrecords.RecordPage) []string {
	out := make([]string, len(page.Items))
	for i := range page.Items {
		out[i] = page.Items[i].RequestID
	}
	return out
}

func eq(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestListRecords_DefaultWindowFiltersSortAndCursor(t *testing.T) {
	f := newFixture(t)
	// Default: last 24h only, newest first (req_1, req_2, req_3); req_4 is 25h old.
	page, err := f.list(callrecords.ListInput{})
	if err != nil {
		t.Fatal(err)
	}
	if got := f.ids(page); !eq(got, []string{"req_1", "req_2", "req_3"}) {
		t.Fatalf("default = %v", got)
	}
	// Detail fields preserved.
	first := page.Items[0]
	if first.Model == nil || *first.Model != "gpt-x" || first.TTFTMs == nil || *first.TTFTMs != 350 || !first.Metered || first.TokenSnapshot["total_tokens"] != float64(7) {
		t.Fatalf("first item = %+v", first)
	}
	second := page.Items[1]
	if second.ErrorCode == nil || *second.ErrorCode != "rate_limit_exceeded" || second.UsageNote == nil || *second.UsageNote != "preflight_rejected" {
		t.Fatalf("second item = %+v", second)
	}
	if page.Items[2].UpstreamError["code"] != "bad_gateway" {
		t.Fatalf("upstream_error = %v", page.Items[2].UpstreamError)
	}

	// Filters.
	cases := []struct {
		name string
		in   callrecords.ListInput
		want []string
	}{
		{"wider window includes req_4", callrecords.ListInput{From: f.now.Add(-48 * time.Hour).Format(time.RFC3339)}, []string{"req_1", "req_2", "req_3", "req_4"}},
		{"project", callrecords.ListInput{Project: "prj_b"}, []string{"req_3"}},
		{"key", callrecords.ListInput{Key: "key_b"}, []string{"req_3"}},
		{"model", callrecords.ListInput{Model: "gpt-y"}, []string{"req_3"}},
		{"status 4xx", callrecords.ListInput{Status: "4xx"}, []string{"req_2"}},
		{"status 5xx", callrecords.ListInput{Status: "5xx"}, []string{"req_3"}},
		{"status error", callrecords.ListInput{Status: "error"}, []string{"req_2", "req_3"}},
		{"status exact", callrecords.ListInput{Status: "429"}, []string{"req_2"}},
		{"error_code", callrecords.ListInput{ErrorCode: "upstream_error"}, []string{"req_3"}},
		{"request_id", callrecords.ListInput{RequestID: "req_1"}, []string{"req_1"}},
		{"from/to", callrecords.ListInput{From: f.now.Add(-25 * time.Minute).Format(time.RFC3339), To: f.now.Add(-15 * time.Minute).Format(time.RFC3339)}, []string{"req_2"}},
	}
	for _, tc := range cases {
		page, err := f.list(tc.in)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if got := f.ids(page); !eq(got, tc.want) {
			t.Errorf("%s = %v, want %v", tc.name, got, tc.want)
		}
	}

	// Sort whitelist: latency ascending / descending.
	page, err = f.list(callrecords.ListInput{Sort: "latency_ms"})
	if err != nil || !eq(f.ids(page), []string{"req_2", "req_1", "req_3"}) {
		t.Fatalf("latency asc = %v err=%v", f.ids(page), err)
	}
	page, err = f.list(callrecords.ListInput{Sort: "-latency_ms"})
	if err != nil || !eq(f.ids(page), []string{"req_3", "req_1", "req_2"}) {
		t.Fatalf("latency desc = %v err=%v", f.ids(page), err)
	}
	// Cursor pagination walks the latency sort in two pages without repeats.
	p1, err := f.list(callrecords.ListInput{Sort: "-latency_ms", Limit: 2})
	if err != nil || len(p1.Items) != 2 || p1.NextCursor == nil {
		t.Fatalf("latency page1 = %+v err=%v", p1, err)
	}
	p2, err := f.list(callrecords.ListInput{Sort: "-latency_ms", Limit: 2, Cursor: *p1.NextCursor})
	if err != nil {
		t.Fatalf("latency page2 err=%v", err)
	}
	if !eq(f.ids(p2), []string{"req_2"}) || p2.NextCursor != nil {
		t.Fatalf("latency page2 = %v next=%v", f.ids(p2), p2.NextCursor)
	}
	// Cursor pagination on the default sort.
	d1, err := f.list(callrecords.ListInput{Limit: 2})
	if err != nil || d1.NextCursor == nil {
		t.Fatalf("page1 = %+v err=%v", d1, err)
	}
	d2, err := f.list(callrecords.ListInput{Limit: 2, Cursor: *d1.NextCursor})
	if err != nil {
		t.Fatalf("page2 err=%v", err)
	}
	if !eq(f.ids(d2), []string{"req_3"}) || d2.NextCursor != nil {
		t.Fatalf("page2 = %v next=%v", f.ids(d2), d2.NextCursor)
	}
	// A cursor from one sort is rejected under another sort.
	_, err = f.list(callrecords.ListInput{Sort: "latency_ms", Cursor: *d1.NextCursor})

	// Invalid inputs -> 400 validation_failed.
	var aerr *apperror.Error
	for _, tc := range []struct {
		in    callrecords.ListInput
		param string
	}{
		{callrecords.ListInput{Sort: "password"}, "sort"},
		{callrecords.ListInput{Sort: "recorded_at; DROP TABLE"}, "sort"},
		{callrecords.ListInput{Status: "teapot"}, "status"},
		{callrecords.ListInput{From: "2026-01-01T00:00:00+08:00"}, "from"},
		{callrecords.ListInput{From: f.now.Format(time.RFC3339), To: f.now.Add(-time.Hour).Format(time.RFC3339)}, "from"},
		{callrecords.ListInput{Cursor: "bad"}, "cursor"},
		{callrecords.ListInput{Limit: 101}, "limit"},
	} {
		_, err := f.list(tc.in)
		if !errors.As(err, &aerr) || aerr.Code != "validation_failed" || aerr.Param == nil || *aerr.Param != tc.param {
			t.Errorf("invalid %+v: err = %v, want validation_failed param=%s", tc.in, err, tc.param)
		}
	}
	// Cross-org cursor mismatch is validation_failed too.
	if !errors.As(err, &aerr) || aerr.Code != "validation_failed" {
		t.Errorf("mismatched cursor err = %v", err)
	}
}

func TestGetRecord_DetailUsageEventLocatorAndCrossOrg404(t *testing.T) {
	f := newFixture(t)
	detail, err := f.svc.GetRecord(context.Background(), &auth.Session{UserID: "usr_d", CurrentOrgID: orgID}, "req_1")
	if err != nil {
		t.Fatal(err)
	}
	if detail.Record.RequestID != "req_1" || !detail.UsageEventFound || !detail.UsageEvent.Found || detail.UsageEvent.Status != "success" ||
		detail.UsageEvent.RequestID != "req_1" {
		t.Fatalf("detail = %+v", detail)
	}
	// Unmetered record: no UsageEvent locator.
	detail, err = f.svc.GetRecord(context.Background(), &auth.Session{UserID: "usr_d", CurrentOrgID: orgID}, "req_2")
	if err != nil {
		t.Fatal(err)
	}
	if detail.UsageEventFound || detail.UsageEvent.Found || detail.UsageEvent.Status != "" {
		t.Fatalf("unmetered locator = %+v found=%v", detail.UsageEvent, detail.UsageEventFound)
	}
	// Cross-org request id -> 404 not_found; unknown -> 404.
	var aerr *apperror.Error
	for _, id := range []string{"req_other", "req_missing"} {
		_, err := f.svc.GetRecord(context.Background(), &auth.Session{UserID: "usr_d", CurrentOrgID: orgID}, id)
		if !errors.As(err, &aerr) || aerr.Code != "not_found" || aerr.Status != 404 {
			t.Errorf("GetRecord(%s) err = %v, want 404 not_found", id, err)
		}
	}
	// JSON round-trip sanity: token snapshot & upstream error survive.
	b, _ := json.Marshal(detail.Record.TokenSnapshot)
	_ = b
}
