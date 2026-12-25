package keys

import (
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/keys"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
)

func keyItemFromView(k *keys.Key) types.APIKeyItem {
	item := types.APIKeyItem{
		ID:        k.ID,
		Name:      k.Name,
		Last4:     k.Last4,
		Status:    k.Status,
		CreatedBy: k.CreatedBy,
		CreatedAt: k.CreatedAt.UTC().Format(time.RFC3339),
	}
	if k.ExpiresAt != nil {
		s := k.ExpiresAt.UTC().Format(time.RFC3339)
		item.ExpiresAt = &s
	}
	if k.LastUsedAt != nil {
		s := k.LastUsedAt.UTC().Format(time.RFC3339)
		item.LastUsedAt = &s
	}
	return item
}

func keyListResp(page *keys.KeyPage) *types.APIKeyListResp {
	items := make([]types.APIKeyItem, len(page.Items))
	for i := range page.Items {
		items[i] = keyItemFromView(&page.Items[i])
	}
	return &types.APIKeyListResp{Items: items, NextCursor: page.NextCursor}
}

func keySecretResp(out *keys.CreateOutput) *types.APIKeySecretResp {
	return &types.APIKeySecretResp{Key: keyItemFromView(&out.Key), Secret: out.Secret}
}

func auditEventItemFromView(ev keys.AuditEvent) types.AuditEventItem {
	before := ev.Before
	if before == nil {
		before = map[string]interface{}{}
	}
	after := ev.After
	if after == nil {
		after = map[string]interface{}{}
	}
	return types.AuditEventItem{
		EventID:    ev.EventID,
		Actor:      ev.Actor,
		Action:     ev.Action,
		TargetType: ev.TargetType,
		TargetID:   ev.TargetID,
		Before:     before,
		After:      after,
		IP:         ev.IP,
		UserAgent:  ev.UserAgent,
		CreatedAt:  ev.CreatedAt.UTC().Format(time.RFC3339),
	}
}
