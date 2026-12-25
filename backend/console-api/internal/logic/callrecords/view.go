package callrecords

import (
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/callrecords"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
)

func recordItemFromView(r *callrecords.Record) types.CallRecordItem {
	return types.CallRecordItem{
		RequestID:     r.RequestID,
		ProjectID:     r.ProjectID,
		APIKeyID:      r.APIKeyID,
		Endpoint:      r.Endpoint,
		Stream:        r.Stream,
		Model:         r.Model,
		HTTPStatus:    r.HTTPStatus,
		ErrorCode:     r.ErrorCode,
		ErrorMessage:  r.ErrorMessage,
		LatencyMs:     r.LatencyMs,
		TTFTMs:        r.TTFTMs,
		Metered:       r.Metered,
		UsageNote:     r.UsageNote,
		TokenSnapshot: r.TokenSnapshot,
		UpstreamError: r.UpstreamError,
		RecordedAt:    r.RecordedAt.UTC().Format(time.RFC3339),
	}
}
