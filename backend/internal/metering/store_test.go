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
	for _, tb := range []string{"usage_events", "call_records", "usage_aggregates"} {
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
	for _, tb := range []string{"usage_events", "call_records", "usage_aggregates"} {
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
