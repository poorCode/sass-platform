package metering_test

import (
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/estimator"
	"github.com/poorCode/sass-platform/backend/internal/metering"
)

// T-MT-01 / T-MT-08: an interrupted streaming request produces a metered
// UsageEvent with status=interrupted; missing upstream usage is estimated
// locally (input from the request, output from received partial content) and
// marked estimated=true with usage_note=usage_missing_interrupted.
func TestBuildInterruptedUsage_EstimatesWhenUpstreamUsageMissing(t *testing.T) {
	est := estimator.New()
	// Unknown family → bytes/4 fallback: 12 bytes input -> 3 tokens, 16 bytes
	// output -> 4 tokens.
	got := metering.BuildInterruptedUsage(est, "claude-x", []byte("hello world!"), []byte("partial output!!"), nil)
	if got.Status != metering.StatusInterrupted || !got.Estimated || got.InputTokens != 3 || got.OutputTokens != 4 || got.TotalTokens != 7 {
		t.Fatalf("interrupted usage = %+v", got)
	}
	// CallRecord metadata via the event builder: usage_note records the reason.
	rec := metering.CallRecord{RequestID: "req_i", HTTPStatus: 200, Model: ptrStr("claude-x"), RecordedAt: time.Now().UTC()}
	ev := metering.BuildInterruptedEvent(rec, "claude-x", "mdl_x", "org_1", "prj_1", "key_1", []byte("hello world!"), []byte("partial output!!"), nil)
	if ev.CallRecord.UsageNote == nil || *ev.CallRecord.UsageNote != metering.NoteUsageMissingInterrupted {
		t.Fatalf("usage_note = %v", ev.CallRecord.UsageNote)
	}
	if !ev.CallRecord.Metered || ev.CallRecord.TokenSnapshot == nil || ev.CallRecord.TokenSnapshot.TotalTokens != 7 {
		t.Fatalf("call record = %+v", ev.CallRecord)
	}
	if ev.UsageEvent == nil || ev.UsageEvent.ModelID != "mdl_x" || ev.UsageEvent.OrgID != "org_1" ||
		ev.UsageEvent.ProjectID != "prj_1" || ev.UsageEvent.APIKeyID != "key_1" || ev.UsageEvent.EventTime.IsZero() {
		t.Fatalf("usage event = %+v", ev.UsageEvent)
	}
}

// When the upstream supplied usage before the interruption it is used as-is
// (estimated=false, no usage_note).
func TestBuildInterruptedUsage_PrefersUpstreamUsage(t *testing.T) {
	est := estimator.New()
	upstream := &metering.UsageEvent{
		InputTokens: 11, OutputTokens: 6, CacheReadTokens: 2, TotalTokens: 17,
		Status: metering.StatusSuccess, UpstreamUsage: []byte(`{"prompt_tokens":11}`),
	}
	got := metering.BuildInterruptedUsage(est, "gpt-4o", []byte("ignored"), []byte("ignored"), upstream)
	if got.Status != metering.StatusInterrupted || got.Estimated || got.InputTokens != 11 || got.OutputTokens != 6 || got.TotalTokens != 17 {
		t.Fatalf("interrupted usage with upstream = %+v", got)
	}
	rec := metering.CallRecord{RequestID: "req_u", HTTPStatus: 200, RecordedAt: time.Now().UTC()}
	ev := metering.BuildInterruptedEvent(rec, "gpt-4o", "mdl_o", "org_1", "prj_1", "key_1", nil, nil, upstream)
	if ev.CallRecord.UsageNote != nil {
		t.Fatalf("usage_note should be nil when upstream usage present: %v", *ev.CallRecord.UsageNote)
	}
	if ev.UsageEvent.Estimated || ev.UsageEvent.Status != metering.StatusInterrupted || ev.CallRecord.TokenSnapshot.CacheReadTokens != 2 {
		t.Fatalf("usage event = %+v snapshot = %+v", ev.UsageEvent, ev.CallRecord.TokenSnapshot)
	}
}

func ptrStr(s string) *string { return &s }

func TestBuildInterruptedUsage_NilEstimatorAndNilUsage(t *testing.T) {
	// nil estimator still estimates via default estimator; empty outputs → 0.
	got := metering.BuildInterruptedUsage(nil, "gpt-4o", nil, nil, nil)
	if got.Status != metering.StatusInterrupted || !got.Estimated || got.TotalTokens != 0 {
		t.Fatalf("nil estimator = %+v", got)
	}
	// Upstream usage with zero total is recomputed as input+output.
	up := &metering.UsageEvent{InputTokens: 3, OutputTokens: 2}
	got = metering.BuildInterruptedUsage(nil, "gpt-4o", nil, nil, up)
	if got.TotalTokens != 5 || got.Status != metering.StatusInterrupted || got.Estimated {
		t.Fatalf("upstream zero total = %+v", got)
	}
}
