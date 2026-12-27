package metering

import (
	"github.com/poorCode/sass-platform/backend/internal/estimator"
)

// BuildInterruptedUsage builds the UsageEvent for an interrupted call
// (docs/data/metering-model.md §2-§3): the call started generating and was
// then interrupted (client disconnect, upstream mid-stream failure, shutdown
// timeout). When the upstream supplied usage (upstream != nil) its token
// values are kept with status=interrupted and estimated=false; otherwise the
// input is estimated from the request bytes and the output from the content
// received so far, with estimated=true and usage_note
// usage_missing_interrupted.
func BuildInterruptedUsage(est *estimator.Estimator, modelName string, inputBytes, outputBytes []byte, upstream *UsageEvent) *UsageEvent {
	if est == nil {
		est = estimator.New()
	}
	if upstream != nil {
		ue := *upstream
		ue.Status = StatusInterrupted
		if ue.TotalTokens == 0 {
			ue.TotalTokens = ue.InputTokens + ue.OutputTokens
		}
		return &ue
	}
	usage := est.EstimateUsage(modelName, inputBytes, outputBytes)
	return &UsageEvent{
		InputTokens:     int64(usage.InputTokens),
		OutputTokens:    int64(usage.OutputTokens),
		CacheReadTokens: int64(usage.CacheReadTokens),
		TotalTokens:     int64(usage.TotalTokens),
		Estimated:       true,
		Status:          StatusInterrupted,
	}
}

// BuildInterruptedEvent assembles the metering Event for an interrupted call:
// the UsageEvent from BuildInterruptedUsage plus the identity/model fields and
// the CallRecord with Metered=true, usage_note=usage_missing_interrupted when
// the usage was estimated, and the token snapshot (NormalizeEvent mirrors it).
func BuildInterruptedEvent(rec CallRecord, modelName, modelID, orgID, projectID, apiKeyID string, inputBytes, outputBytes []byte, upstream *UsageEvent) Event {
	ue := BuildInterruptedUsage(nil, modelName, inputBytes, outputBytes, upstream)
	ue.RequestID = rec.RequestID
	ue.OrgID = orgID
	ue.ProjectID = projectID
	ue.APIKeyID = apiKeyID
	if ue.UserID == "" {
		// Personal API Key attribution carried on the call record (T-PQ-04).
		ue.UserID = rec.UserID
	}
	ue.ModelID = modelID
	ue.ModelName = modelName
	if ue.EventTime.IsZero() {
		ue.EventTime = rec.RecordedAt
	}
	rec.Metered = true
	if ue.Estimated {
		note := NoteUsageMissingInterrupted
		rec.UsageNote = &note
	}
	ev := Event{CallRecord: rec, UsageEvent: ue}
	return NormalizeEvent(ev)
}
