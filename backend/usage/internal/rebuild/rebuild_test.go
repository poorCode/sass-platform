package rebuild_test

import (
	"context"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/metering"
	"github.com/poorCode/sass-platform/backend/internal/partition"
	"github.com/poorCode/sass-platform/backend/usage/internal/rebuild"
)

// T-MT-06: daily rebuild recomputes day buckets from usage_events (replaces yesterday and earlier).
func TestRebuildDay_ReplacesDayBucketsFromUsageEvents(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	ctx := context.Background()
	// Two months so the day partition exists; use the current month of the
	// event time and ensure partitions for it.
	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	for _, tb := range []string{"usage_events", "call_records", "usage_aggregates"} {
		if _, err := partition.EnsureMonth(ctx, db, tb, at); err != nil {
			t.Fatal(err)
		}
	}
	w := metering.NewPGWriter()
	mk := func(reqID string, ts time.Time, in, out, cache int64, status string, est bool) metering.Event {
		return metering.Event{
			CallRecord: metering.CallRecord{
				RequestID: reqID, OrgID: "org_1", ProjectID: "prj_1", APIKeyID: "key_1",
				Endpoint: "/v1/chat/completions", HTTPStatus: 200, Metered: true, RecordedAt: ts,
			},
			UsageEvent: &metering.UsageEvent{
				RequestID: reqID, OrgID: "org_1", ProjectID: "prj_1", APIKeyID: "key_1",
				ModelID: "mdl_1", ModelName: "m", InputTokens: in, OutputTokens: out,
				CacheReadTokens: cache, TotalTokens: in + out, Estimated: est, Status: status, EventTime: ts,
			},
		}
	}
	events := []metering.Event{
		mk("r1", at, 10, 5, 0, metering.StatusSuccess, false),
		mk("r2", at.Add(time.Hour), 7, 3, 1, metering.StatusInterrupted, true),
		mk("r3", at.Add(2*time.Hour), 20, 10, 0, metering.StatusSuccess, false),
		mk("r4", at.AddDate(0, 0, 1), 1, 1, 0, metering.StatusSuccess, false), // next day: must not leak into Dec 15
	}
	for _, ev := range events {
		if _, err := w.Write(ctx, db, ev); err != nil {
			t.Fatal(err)
		}
	}
	// Corrupt the incremental aggregates for Dec 15 (simulate drift) and add
	// a stray row that the rebuild must remove.
	day := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	if _, err := db.Exec(`UPDATE usage_aggregates SET total_tokens = 999999 WHERE granularity='day' AND bucket_start=$1`, day); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO usage_aggregates (granularity, bucket_start, org_id, project_id, api_key_id, model_id, requests)
		VALUES ('day', $1, 'org_1', 'prj_stray', 'key_1', 'mdl_1', 5)`, day); err != nil {
		t.Fatal(err)
	}
	// An hour-granularity row for the same day must be left untouched.
	var hourBefore int64
	if err := db.QueryRow(`SELECT count(*) FROM usage_aggregates WHERE granularity='hour' AND bucket_start >= $1 AND bucket_start < $2`, day, day.AddDate(0, 0, 1)).Scan(&hourBefore); err != nil {
		t.Fatal(err)
	}

	rep, err := rebuild.Day(ctx, db, day)
	if err != nil {
		t.Fatalf("rebuild.Day: %v", err)
	}
	if rep.Day != day || rep.Rows != 1 {
		t.Fatalf("report = %+v", rep)
	}
	var requests, input, output, cache, total, interrupted, estimated int64
	if err := db.QueryRow(`SELECT requests, input_tokens, output_tokens, cache_read_tokens, total_tokens, interrupted_requests, estimated_events
		FROM usage_aggregates WHERE granularity='day' AND bucket_start=$1 AND project_id='prj_1'`, day).
		Scan(&requests, &input, &output, &cache, &total, &interrupted, &estimated); err != nil {
		t.Fatalf("read rebuilt row: %v", err)
	}
	if requests != 3 || input != 37 || output != 18 || cache != 1 || total != 55 || interrupted != 1 || estimated != 1 {
		t.Fatalf("rebuilt = requests %d input %d output %d cache %d total %d interrupted %d estimated %d",
			requests, input, output, cache, total, interrupted, estimated)
	}
	// Stray project row removed.
	var stray int
	_ = db.QueryRow(`SELECT count(*) FROM usage_aggregates WHERE granularity='day' AND bucket_start=$1 AND project_id='prj_stray'`, day).Scan(&stray)
	if stray != 0 {
		t.Fatalf("stray row survived rebuild: %d", stray)
	}
	// Hour rows untouched.
	var hourAfter int64
	_ = db.QueryRow(`SELECT count(*) FROM usage_aggregates WHERE granularity='hour' AND bucket_start >= $1 AND bucket_start < $2`, day, day.AddDate(0, 0, 1)).Scan(&hourAfter)
	if hourAfter != hourBefore {
		t.Fatalf("hour rows changed: %d -> %d", hourBefore, hourAfter)
	}
	// Rebuild is idempotent.
	if _, err := rebuild.Day(ctx, db, day); err != nil {
		t.Fatalf("second rebuild.Day: %v", err)
	}
	var total2 int64
	_ = db.QueryRow(`SELECT total_tokens FROM usage_aggregates WHERE granularity='day' AND bucket_start=$1 AND project_id='prj_1'`, day).Scan(&total2)
	if total2 != 55 {
		t.Fatalf("after second rebuild total = %d", total2)
	}
	// The next day's incremental row (1+1=2 tokens) is untouched by the Dec 15 rebuild.
	next := day.AddDate(0, 0, 1)
	var nextTotal int64
	_ = db.QueryRow(`SELECT total_tokens FROM usage_aggregates WHERE granularity='day' AND bucket_start=$1 AND project_id='prj_1'`, next).Scan(&nextTotal)
	if nextTotal != 2 {
		t.Fatalf("next-day total = %d, want 2", nextTotal)
	}
}

// BeforeAndEarlier rebuilds yesterday and earlier days: it never touches
// today's (in-progress) day bucket.
func TestBeforeAndEarlier_SkipsToday(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	day1 := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	day2 := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	today := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	for _, tb := range []string{"usage_events", "call_records", "usage_aggregates"} {
		if _, err := partition.EnsureMonth(ctx, db, tb, now); err != nil {
			t.Fatal(err)
		}
	}
	w := metering.NewPGWriter()
	for _, at := range []time.Time{day1.Add(time.Hour), day2.Add(time.Hour), today.Add(time.Hour)} {
		reqID := "r_" + at.Format("20060102")
		if _, err := w.Write(ctx, db, metering.Event{
			CallRecord: metering.CallRecord{RequestID: reqID, OrgID: "org_1", ProjectID: "prj_1", APIKeyID: "key_1",
				Endpoint: "/v1/chat/completions", HTTPStatus: 200, Metered: true, RecordedAt: at},
			UsageEvent: &metering.UsageEvent{RequestID: reqID, OrgID: "org_1", ProjectID: "prj_1", APIKeyID: "key_1",
				ModelID: "mdl_1", ModelName: "m", InputTokens: 4, OutputTokens: 1, TotalTokens: 5, Status: metering.StatusSuccess, EventTime: at},
		}); err != nil {
			t.Fatal(err)
		}
	}
	// Corrupt all three day rows.
	if _, err := db.Exec(`UPDATE usage_aggregates SET total_tokens = 0 WHERE granularity = 'day'`); err != nil {
		t.Fatal(err)
	}
	rep, err := rebuild.BeforeAndEarlier(ctx, db, now, 7)
	if err != nil {
		t.Fatalf("BeforeAndEarlier: %v", err)
	}
	if len(rep.Days) != 7 || rep.Days[0].Equal(day2) == false || rep.Days[1].Equal(day1) == false {
		t.Fatalf("rebuilt days = %v, want 7 days starting with Dec 15 and Dec 14", rep.Days)
	}
	for _, d := range rep.Days {
		if d.Equal(today) || d.After(today) {
			t.Fatalf("today rebuilt: %v", rep.Days)
		}
	}
	get := func(day time.Time) int64 {
		var n int64
		if err := db.QueryRow(`SELECT total_tokens FROM usage_aggregates WHERE granularity='day' AND bucket_start=$1 AND project_id='prj_1'`, day).Scan(&n); err != nil {
			t.Fatalf("read %s: %v", day, err)
		}
		return n
	}
	if get(day1) != 5 || get(day2) != 5 {
		t.Fatalf("rebuilt totals = %d, %d", get(day1), get(day2))
	}
	if get(today) != 0 {
		t.Fatalf("today's bucket was rebuilt (%d); it must be left to incremental aggregation", get(today))
	}
}

// Day fails on a nil or closed database and BeforeAndEarlier clamps days < 1
// to yesterday only.
func TestRebuild_ErrorsAndClamping(t *testing.T) {
	ctx := context.Background()
	day := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	if _, err := rebuild.Day(ctx, nil, day); err == nil {
		t.Fatal("Day(nil) succeeded")
	}
	db, _ := dbtest.TempDB(t)
	_ = db.Close()
	if _, err := rebuild.Day(ctx, db, day); err == nil {
		t.Fatal("Day(closed db) succeeded")
	}
	if _, err := rebuild.BeforeAndEarlier(ctx, db, day, 0); err == nil {
		t.Fatal("BeforeAndEarlier(closed db) succeeded")
	}
	db2, _ := dbtest.TempDB(t)
	rep, err := rebuild.BeforeAndEarlier(ctx, db2, time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Days) != 1 || !rep.Days[0].Equal(time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("clamped days = %v", rep.Days)
	}
}
