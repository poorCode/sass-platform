package usage

import (
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
	"github.com/poorCode/sass-platform/backend/console-api/internal/usage"
)

func bucketFromView(b *usage.Bucket) types.UsageBucket {
	return types.UsageBucket{
		BucketStart:         b.BucketStart.UTC().Format(time.RFC3339),
		DimensionValue:      b.DimensionValue,
		ProjectID:           b.ProjectID,
		APIKeyID:            b.APIKeyID,
		ModelID:             b.ModelID,
		Requests:            b.Requests,
		InputTokens:         b.InputTokens,
		OutputTokens:        b.OutputTokens,
		CacheReadTokens:     b.CacheReadTokens,
		TotalTokens:         b.TotalTokens,
		InterruptedRequests: b.InterruptedRequests,
		EstimatedEvents:     b.EstimatedEvents,
	}
}

func exportJobRespFromView(j *usage.ExportJob) *types.ExportJobResp {
	resp := &types.ExportJobResp{
		ID:          j.ID,
		Status:      j.Status,
		DownloadURL: j.DownloadURL,
		RowCount:    j.RowCount,
		Error:       j.Error,
		CreatedAt:   j.CreatedAt.UTC().Format(time.RFC3339),
	}
	if j.CompletedAt != nil {
		s := j.CompletedAt.UTC().Format(time.RFC3339)
		resp.CompletedAt = &s
	}
	return resp
}
