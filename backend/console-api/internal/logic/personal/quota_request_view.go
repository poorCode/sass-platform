package personal

import (
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/quotarequests"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
)

// quotaRequestItemFromView maps the service view to the personal response
// item (quota_requests endpoints, docs/api/console-api.md §2.10).
func quotaRequestItemFromView(r *quotarequests.Request) types.QuotaRequestItem {
	item := types.QuotaRequestItem{
		RequestID:        r.RequestID,
		RequestedPTMicro: r.RequestedPTMicro,
		Reason:           r.Reason,
		Status:           r.Status,
		CreatedAt:        r.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:        r.UpdatedAt.UTC().Format(time.RFC3339),
	}
	if r.DecisionNote != nil {
		v := *r.DecisionNote
		item.DecisionNote = &v
	}
	if r.DecidedAt != nil {
		s := r.DecidedAt.UTC().Format(time.RFC3339)
		item.DecidedAt = &s
	}
	return item
}
