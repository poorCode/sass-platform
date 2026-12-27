package metering_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/metering"
	"github.com/poorCode/sass-platform/backend/internal/partition"
)

func testEvent(at time.Time, reqID string, total int64) metering.Event {
	status := metering.StatusSuccess
	return metering.Event{
		CallRecord: metering.CallRecord{
			RequestID:  reqID,
			OrgID:      "org_test",
			ProjectID:  "prj_test",
			APIKeyID:   "key_test",
			Endpoint:   "/v1/chat/completions",
			HTTPStatus: 200,
			Metered:    true,
			RecordedAt: at,
		},
		UsageEvent: &metering.UsageEvent{
			RequestID:    reqID,
			OrgID:        "org_test",
			ProjectID:    "prj_test",
			APIKeyID:     "key_test",
			ModelID:      "mdl_test",
			ModelName:    "gpt-x",
			InputTokens:  total - 5,
			OutputTokens: 5,
			TotalTokens:  total,
			Status:       status,
			EventTime:    at,
		},
	}
}

func TestPGWriter_WriteInsertsDetailsAndIncrementsAggregates(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	at := time.Date(2026, 12, 15, 10, 25, 0, 0, time.UTC)
	if _, err := partition.EnsureMonth(context.Background(), db, "usage_events", at); err != nil {
		t.Fatal(err)
	}
	if _, err := partition.EnsureMonth(context.Background(), db, "usage_aggregates", at); err != nil {
		t.Fatal(err)
	}
	if _, err := partition.EnsureMonth(context.Background(), db, "usage_costs", at); err != nil {
		t.Fatal(err)
	}
	w := metering.NewPGWriter()
	res, err := w.Write(context.Background(), db, testEvent(at, "req_1", 15))
	if err != nil {
		t.Fatalf("Write: %v", err)
	}
	if !res.CallRecordInserted || !res.UsageEventInserted {
		t.Fatalf("result = %+v", res)
	}
	// Re-delivery is idempotent: nothing inserted, no aggregate increment.
	res, err = w.Write(context.Background(), db, testEvent(at, "req_1", 15))
	if err != nil {
		t.Fatalf("Write duplicate: %v", err)
	}
	if res.CallRecordInserted || res.UsageEventInserted || !res.Duplicate || res.PayloadMismatch {
		t.Fatalf("duplicate result = %+v", res)
	}
	// Late/out-of-order event in a different hour bucket is additive; the
	// same hour bucket accumulates.
	if _, err := w.Write(context.Background(), db, testEvent(at.Add(10*time.Minute), "req_2", 7)); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(context.Background(), db, testEvent(at.Add(2*time.Hour), "req_3", 20)); err != nil {
		t.Fatal(err)
	}
	assertCount(t, db, `SELECT count(*) FROM usage_events`, 3)
	assertCount(t, db, `SELECT count(*) FROM call_records`, 3)
	hour := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	assertCount(t, db, `SELECT total_tokens FROM usage_aggregates WHERE granularity='hour' AND bucket_start=$1 AND project_id='prj_test'`, 22, hour)
	assertCount(t, db, `SELECT total_tokens FROM usage_aggregates WHERE granularity='hour' AND bucket_start=$1 AND project_id='prj_test'`, 20, hour.Add(2*time.Hour))
	assertCount(t, db, `SELECT total_tokens FROM usage_aggregates WHERE granularity='day' AND bucket_start=$1 AND project_id='prj_test'`, 42,
		time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC))
	// requests counts intraday across hour buckets on the day bucket.
	assertCount(t, db, `SELECT requests FROM usage_aggregates WHERE granularity='day' AND bucket_start=$1 AND project_id='prj_test'`, 3,
		time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC))
}

func TestPGWriter_SameIDDifferentPayloadKeepsFirstAndFlagsMismatch(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	for _, tb := range []string{"usage_events", "call_records", "usage_aggregates", "usage_costs"} {
		if _, err := partition.EnsureMonth(context.Background(), db, tb, at); err != nil {
			t.Fatal(err)
		}
	}
	w := metering.NewPGWriter()
	if _, err := w.Write(context.Background(), db, testEvent(at, "req_dup", 15)); err != nil {
		t.Fatal(err)
	}
	res, err := w.Write(context.Background(), db, testEvent(at, "req_dup", 99))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Duplicate || !res.PayloadMismatch {
		t.Fatalf("result = %+v, want duplicate with payload mismatch", res)
	}
	assertCount(t, db, `SELECT total_tokens FROM usage_events WHERE request_id='req_dup'`, 15)
	assertCount(t, db, `SELECT total_tokens FROM usage_aggregates WHERE granularity='day' AND bucket_start=$1`, 15,
		time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC))
}

func TestPGWriter_UnmeteredEventOnlyWritesCallRecord(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	at := time.Date(2026, 12, 15, 11, 0, 0, 0, time.UTC)
	for _, tb := range []string{"usage_events", "call_records", "usage_aggregates", "usage_costs"} {
		if _, err := partition.EnsureMonth(context.Background(), db, tb, at); err != nil {
			t.Fatal(err)
		}
	}
	note := metering.NotePreflightRejected
	errCode := "rate_limit_exceeded"
	ev := metering.Event{CallRecord: metering.CallRecord{
		RequestID: "req_rej", OrgID: "org_test", ProjectID: "prj_test", APIKeyID: "key_test",
		Endpoint: "/v1/chat/completions", HTTPStatus: 429, ErrorCode: &errCode,
		UsageNote: &note, Metered: false, RecordedAt: at,
	}}
	res, err := metering.NewPGWriter().Write(context.Background(), db, ev)
	if err != nil {
		t.Fatal(err)
	}
	if !res.CallRecordInserted || res.UsageEventInserted {
		t.Fatalf("result = %+v", res)
	}
	assertCount(t, db, `SELECT count(*) FROM usage_events`, 0)
	assertCount(t, db, `SELECT count(*) FROM call_records WHERE request_id='req_rej' AND metered=false`, 1)
	assertCount(t, db, `SELECT count(*) FROM usage_aggregates`, 0)
	// Re-delivery of a call-record-only event is also idempotent.
	res, err = metering.NewPGWriter().Write(context.Background(), db, ev)
	if err != nil {
		t.Fatal(err)
	}
	if res.CallRecordInserted || !res.Duplicate || res.PayloadMismatch {
		t.Fatalf("duplicate result = %+v", res)
	}
}

// assertCount scans a single integer column from query.
func assertCount(t *testing.T, db *sql.DB, query string, want int64, args ...any) {
	t.Helper()
	var got int64
	if err := db.QueryRow(query, args...).Scan(&got); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	if got != want {
		t.Fatalf("query %q = %d, want %d", query, got, want)
	}
}

// T-MT-03: out-of-order / late events are accepted regardless of watermark;
// aggregates are purely additive.
func TestPGWriter_OutOfOrderEventsAreAccepted(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	for _, tb := range []string{"usage_events", "call_records", "usage_aggregates", "usage_costs"} {
		if _, err := partition.EnsureMonth(context.Background(), db, tb, at); err != nil {
			t.Fatal(err)
		}
	}
	w := metering.NewPGWriter()
	// Event for 12:00 arrives first, then an earlier event for 09:00, then an
	// even later one for the same day.
	for _, tc := range []struct {
		id  string
		ts  time.Time
		tot int64
	}{
		{"req_1200", at.Add(2 * time.Hour), 30},
		{"req_0900", at.Add(-1 * time.Hour), 10},
		{"req_1100", at.Add(1 * time.Hour), 20},
	} {
		res, err := w.Write(context.Background(), db, testEvent(tc.ts, tc.id, tc.tot))
		if err != nil || !res.UsageEventInserted {
			t.Fatalf("late event %s: %+v err %v", tc.id, res, err)
		}
	}
	day := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	assertCount(t, db, `SELECT total_tokens FROM usage_aggregates WHERE granularity='day' AND bucket_start=$1`, 60, day)
	assertCount(t, db, `SELECT requests FROM usage_aggregates WHERE granularity='day' AND bucket_start=$1`, 3, day)
	assertCount(t, db, `SELECT total_tokens FROM usage_aggregates WHERE granularity='hour' AND bucket_start=$1`, 10, at.Add(-1*time.Hour))
	assertCount(t, db, `SELECT total_tokens FROM usage_aggregates WHERE granularity='hour' AND bucket_start=$1`, 30, at.Add(2*time.Hour))
}

// T-MT-10: the application role sass_app can INSERT/SELECT the append-only
// detail tables and dedup registries (the consumer path works as sass_app),
// but UPDATE/DELETE are rejected both by privilege and by the trigger; no
// code path updates or deletes usage_events / call_records.
func TestAppendOnly_AppRoleCanInsertButNotUpdateOrDelete(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	for _, tb := range []string{"usage_events", "call_records", "usage_aggregates", "usage_costs"} {
		if _, err := partition.EnsureMonth(context.Background(), db, tb, at); err != nil {
			t.Fatal(err)
		}
	}
	// INSERT/SELECT as sass_app works for the consumer path (append-only detail
	// tables + dedup registries + read/write aggregates).
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`SET LOCAL ROLE sass_app`); err != nil {
		t.Fatalf("set role sass_app: %v", err)
	}
	if _, err := tx.Exec(`INSERT INTO usage_event_keys (request_id, event_time) VALUES ('req_app', $1)`, at); err != nil {
		t.Fatalf("sass_app insert usage_event_keys: %v", err)
	}
	if _, err := tx.Exec(`INSERT INTO usage_events (request_id, org_id, project_id, api_key_id, model_id, model_name,
		input_tokens, output_tokens, total_tokens, status, event_time)
		VALUES ('req_app', 'o', 'p', 'k', 'm', 'm', 1, 1, 2, 'success', $1)`, at); err != nil {
		t.Fatalf("sass_app insert usage_events: %v", err)
	}
	if _, err := tx.Exec(`INSERT INTO usage_aggregates (granularity, bucket_start, org_id, project_id, api_key_id, model_id, user_id, requests, total_tokens)
		VALUES ('day', '2026-12-15T00:00:00Z', 'o', 'p', 'k', 'm', 'usr_a', 1, 2)
		ON CONFLICT (granularity, bucket_start, project_id, api_key_id, model_id, user_id)
		DO UPDATE SET requests = usage_aggregates.requests + 1`); err != nil {
		t.Fatalf("sass_app upsert usage_aggregates: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit as sass_app: %v", err)
	}
	// UPDATE/DELETE denied to sass_app (privilege check, separate tx so one
	// error does not abort the other checks).
	for _, q := range []string{
		`UPDATE usage_events SET total_tokens = 999 WHERE request_id = 'req_app'`,
		`DELETE FROM usage_events WHERE request_id = 'req_app'`,
		`UPDATE call_records SET http_status = 500`,
	} {
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(`SET LOCAL ROLE sass_app`); err != nil {
			t.Fatal(err)
		}
		_, err = tx.Exec(q)
		_ = tx.Rollback()
		if err == nil {
			t.Fatalf("sass_app %q succeeded, want permission denied", q)
		}
	}
	assertCount(t, db, `SELECT total_tokens FROM usage_events WHERE request_id='req_app'`, 2)
	// As superuser the row-level trigger still rejects UPDATE/DELETE.
	if _, err := db.Exec(`UPDATE usage_events SET total_tokens = 999 WHERE request_id = 'req_app'`); err == nil {
		t.Fatal("trigger did not reject UPDATE usage_events")
	}
	if _, err := db.Exec(`INSERT INTO call_records (request_id, org_id, project_id, api_key_id, endpoint, http_status, latency_ms, recorded_at)
		VALUES ('req_cr', 'o', 'p', 'k', '/v1/chat/completions', 200, 0, $1)`, at); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DELETE FROM call_records`); err == nil {
		t.Fatal("trigger did not reject DELETE call_records")
	}
}

// WriteBatch writes the whole batch in one transaction: one invalid event
// rolls back the entire batch (the consumer redelivers via XAUTOCLAIM).
func TestWriteBatch_AllOrNothing(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	for _, tb := range []string{"usage_events", "call_records", "usage_aggregates", "usage_costs"} {
		if _, err := partition.EnsureMonth(context.Background(), db, tb, at); err != nil {
			t.Fatal(err)
		}
	}
	w := metering.NewPGWriter()
	good := testEvent(at, "req_good", 15)
	bad := metering.Event{CallRecord: metering.CallRecord{RequestID: ""}}
	if _, err := w.WriteBatch(context.Background(), db, []metering.Event{good, bad}); err == nil {
		t.Fatal("WriteBatch accepted an event without request_id")
	}
	assertCount(t, db, `SELECT count(*) FROM usage_events`, 0)
	assertCount(t, db, `SELECT count(*) FROM usage_event_keys`, 0)

	res, err := w.WriteBatch(context.Background(), db, []metering.Event{good, testEvent(at, "req_good2", 5)})
	if err != nil {
		t.Fatalf("WriteBatch valid: %v", err)
	}
	if len(res) != 2 || !res[0].UsageEventInserted || !res[1].UsageEventInserted {
		t.Fatalf("results = %+v", res)
	}
	assertCount(t, db, `SELECT count(*) FROM usage_events`, 2)
	// Empty batch is a no-op; nil db errors.
	if res, err := w.WriteBatch(context.Background(), db, nil); err != nil || res != nil {
		t.Fatalf("empty batch = %v err %v", res, err)
	}
	if _, err := w.WriteBatch(context.Background(), nil, []metering.Event{good}); err == nil {
		t.Fatal("WriteBatch nil db accepted")
	}
	if _, err := w.Write(context.Background(), nil, good); err == nil {
		t.Fatal("Write nil db accepted")
	}
}

// Write defaults recorded_at/event_time when zero and fills identity fields
// from the call record; a nil UsageEvent is unmetered.
func TestWrite_DefaultsAndIdentityFallback(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	now := time.Now().UTC()
	for _, tb := range []string{"usage_events", "call_records", "usage_aggregates", "usage_costs"} {
		if _, err := partition.EnsureMonth(context.Background(), db, tb, now); err != nil {
			t.Fatal(err)
		}
	}
	ev := metering.Event{
		CallRecord: metering.CallRecord{
			RequestID: "req_def", OrgID: "org_d", ProjectID: "prj_d", APIKeyID: "key_d",
			Endpoint: "/v1/embeddings", HTTPStatus: 200, Metered: true,
		},
		UsageEvent: &metering.UsageEvent{
			RequestID: "req_def", ModelID: "mdl_msgs", ModelName: "m", TotalTokens: 4,
		},
	}
	// UsageEvent identity fields empty → inherited from CallRecord; times
	// default to now.
	if _, err := metering.NewPGWriter().Write(context.Background(), db, ev); err != nil {
		t.Fatalf("Write: %v", err)
	}
	var org, project, key, status string
	if err := db.QueryRow(`SELECT org_id, project_id, api_key_id, status FROM usage_events WHERE request_id='req_def'`).Scan(&org, &project, &key, &status); err != nil {
		t.Fatal(err)
	}
	if org != "org_d" || project != "prj_d" || key != "key_d" || status != metering.StatusSuccess {
		t.Fatalf("inherited = %s %s %s %s", org, project, key, status)
	}
	// Metric counters: nil NoopObserver methods exist.
	(&metering.NoopObserver{}).Observe(metering.Signal{Kind: metering.SignalDuplicate})
}
