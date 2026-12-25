package metering_test

import (
	"context"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/metering"
	"github.com/poorCode/sass-platform/backend/internal/partition"
)

// Usage query semantics read usage_aggregates (docs/data/metering-model.md
// §8): bucket granularity hour/day, half-open [from, to), optional filters
// project/key/model; org-level is a sum across projects (org_id is carried on
// every bucket).
func TestQueryAggregates_ReadsBucketsWithFilters(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	ctx := context.Background()
	day1 := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	for _, tb := range []string{"usage_events", "call_records", "usage_aggregates"} {
		if _, err := partition.EnsureMonth(ctx, db, tb, day1); err != nil {
			t.Fatal(err)
		}
	}
	w := metering.NewPGWriter()
	at := day1.Add(10 * time.Hour)
	ev := testEvent(at, "req_q1", 15)
	ev.UsageEvent.OrgID = "org_a"
	ev.CallRecord.OrgID = "org_a"
	if _, err := w.Write(ctx, db, ev); err != nil {
		t.Fatal(err)
	}
	ev2 := testEvent(at.Add(time.Hour), "req_q2", 25)
	ev2.UsageEvent.OrgID = "org_a"
	ev2.UsageEvent.ProjectID = "prj_other"
	ev2.UsageEvent.APIKeyID = "key_other"
	ev2.UsageEvent.ModelID = "mdl_other"
	ev2.CallRecord.OrgID = "org_a"
	if _, err := w.Write(ctx, db, ev2); err != nil {
		t.Fatal(err)
	}
	// Day granularity filtered by project.
	got, err := metering.QueryAggregates(ctx, db, metering.AggregateQuery{
		Granularity: metering.GranularityDay,
		OrgID:       "org_a",
		ProjectID:   "prj_test",
		From:        day1,
		To:          day1.AddDate(0, 0, 1),
	})
	if err != nil {
		t.Fatalf("QueryAggregates: %v", err)
	}
	if len(got) != 1 || got[0].TotalTokens != 15 || got[0].Requests != 1 || !got[0].BucketStart.Equal(day1) {
		t.Fatalf("buckets = %+v", got)
	}
	// Org level aggregates across projects (two projects in the same hour).
	hourAll, err := metering.QueryAggregates(ctx, db, metering.AggregateQuery{
		Granularity: metering.GranularityHour,
		OrgID:       "org_a",
		From:        day1,
		To:          day1.AddDate(0, 0, 1),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(hourAll) != 2 {
		t.Fatalf("hour buckets = %+v, want 2", hourAll)
	}
	// Model filter.
	byModel, err := metering.QueryAggregates(ctx, db, metering.AggregateQuery{
		Granularity: metering.GranularityDay, OrgID: "org_a", ModelID: "mdl_other",
		From: day1, To: day1.AddDate(0, 0, 1),
	})
	if err != nil || len(byModel) != 1 || byModel[0].TotalTokens != 25 {
		t.Fatalf("by model = %+v err %v", byModel, err)
	}
	// Half-open range: [from, to) excludes a bucket starting at to.
	empty, err := metering.QueryAggregates(ctx, db, metering.AggregateQuery{
		Granularity: metering.GranularityDay, OrgID: "org_a",
		From: day1.AddDate(0, 0, 1), To: day1.AddDate(0, 0, 2),
	})
	if err != nil || len(empty) != 0 {
		t.Fatalf("range after day1 = %+v err %v", empty, err)
	}
	// Tenant isolation: another org sees nothing.
	other, err := metering.QueryAggregates(ctx, db, metering.AggregateQuery{
		Granularity: metering.GranularityDay, OrgID: "org_b",
		From: day1, To: day1.AddDate(0, 0, 1),
	})
	if err != nil || len(other) != 0 {
		t.Fatalf("org_b sees %+v err %v", other, err)
	}
	// Invalid granularity rejected.
	if _, err := metering.QueryAggregates(ctx, db, metering.AggregateQuery{Granularity: "week", OrgID: "org_a"}); err == nil {
		t.Fatal("invalid granularity accepted")
	}
}
