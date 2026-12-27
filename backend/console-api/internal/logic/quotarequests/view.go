package quotarequests

import (
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/quotarequests"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
)

// adminQuotaRequestItemFromView maps the service view to the Owner/Admin
// response item (docs/api/console-api.md §2.11).
func adminQuotaRequestItemFromView(r *quotarequests.AdminRequest) types.AdminQuotaRequestItem {
	item := types.AdminQuotaRequestItem{
		RequestID:        r.RequestID,
		UserID:           r.UserID,
		Email:            r.Email,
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
	if r.DecidedBy != nil {
		v := *r.DecidedBy
		item.DecidedBy = &v
	}
	if r.DecidedAt != nil {
		s := r.DecidedAt.UTC().Format(time.RFC3339)
		item.DecidedAt = &s
	}
	return item
}
