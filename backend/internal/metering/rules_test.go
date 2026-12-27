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

// T-PQ-04: an interrupted event built from a personal-key call record carries
// the owning user on both the CallRecord and the UsageEvent.
func TestBuildInterruptedEvent_CarriesUserID(t *testing.T) {
	rec := metering.CallRecord{RequestID: "req_i_user", UserID: "usr_a", HTTPStatus: 200, RecordedAt: time.Now().UTC()}
	ev := metering.BuildInterruptedEvent(rec, "gpt-x", "mdl_x", "org_1", "prj_1", "pky_1", []byte("hi"), []byte("yo"), nil)
	if ev.CallRecord.UserID != "usr_a" || ev.UsageEvent == nil || ev.UsageEvent.UserID != "usr_a" {
		t.Fatalf("interrupted event user = %q / %+v, want usr_a", ev.CallRecord.UserID, ev.UsageEvent)
	}
	// Upstream usage keeps its own user id when set; otherwise inherits.
	up := &metering.UsageEvent{InputTokens: 1, OutputTokens: 1, TotalTokens: 2, UserID: "usr_b"}
	ev = metering.BuildInterruptedEvent(rec, "gpt-x", "mdl_x", "org_1", "prj_1", "pky_1", nil, nil, up)
	if ev.UsageEvent.UserID != "usr_b" || ev.CallRecord.UserID != "usr_a" {
		t.Fatalf("upstream user = %+v, want usr_b", ev.UsageEvent)
	}
	// Project key call (empty user) stays empty.
	ev = metering.BuildInterruptedEvent(metering.CallRecord{RequestID: "req_k", HTTPStatus: 200}, "gpt-x", "mdl_x", "o", "p", "key_1", nil, nil, nil)
	if ev.CallRecord.UserID != "" || ev.UsageEvent.UserID != "" {
		t.Fatalf("project-key interrupted user = %q / %q, want empty", ev.CallRecord.UserID, ev.UsageEvent.UserID)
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

// T-PQ-04: NormalizeEvent keeps attribution consistent between the call
// record and its usage event (a personal key's user id is mirrored onto
// whichever side lacks it; project key events stay empty).
func TestNormalizeEvent_MirrorsUserID(t *testing.T) {
	ev := metering.NormalizeEvent(metering.Event{
		CallRecord: metering.CallRecord{RequestID: "req_n1", UserID: "usr_a"},
		UsageEvent: &metering.UsageEvent{RequestID: "req_n1", ModelID: "m", TotalTokens: 3},
	})
	if ev.CallRecord.UserID != "usr_a" || ev.UsageEvent.UserID != "usr_a" {
		t.Fatalf("call/usage user = %q/%q, want usr_a/usr_a", ev.CallRecord.UserID, ev.UsageEvent.UserID)
	}
	ev = metering.NormalizeEvent(metering.Event{
		CallRecord: metering.CallRecord{RequestID: "req_n2"},
		UsageEvent: &metering.UsageEvent{RequestID: "req_n2", ModelID: "m", TotalTokens: 3, UserID: "usr_b"},
	})
	if ev.CallRecord.UserID != "usr_b" || ev.UsageEvent.UserID != "usr_b" {
		t.Fatalf("call/usage user = %q/%q, want usr_b/usr_b", ev.CallRecord.UserID, ev.UsageEvent.UserID)
	}
}
