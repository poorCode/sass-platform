package personal

import (
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/personalkeys"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
)

func keyItemFromView(k *personalkeys.Key) types.PersonalAPIKeyItem {
	item := types.PersonalAPIKeyItem{
		KeyID:       k.KeyID,
		Last4:       k.Last4,
		Masked:      k.Masked,
		Status:      k.Status,
		CreatedAt:   k.CreatedAt.UTC().Format(time.RFC3339),
		ProjectID:   k.ProjectID,
		ProjectName: k.ProjectName,
	}
	if k.LastUsedAt != nil {
		s := k.LastUsedAt.UTC().Format(time.RFC3339)
		item.LastUsedAt = &s
	}
	if k.ExpiresAt != nil {
		s := k.ExpiresAt.UTC().Format(time.RFC3339)
		item.ExpiresAt = &s
	}
	return item
}

func keyResp(view *personalkeys.View) *types.PersonalAPIKeyResp {
	resp := &types.PersonalAPIKeyResp{HasActiveProject: view.HasActiveProject}
	if view.Key != nil {
		item := keyItemFromView(view.Key)
		resp.Key = &item
	}
	return resp
}

func keySecretResp(out *personalkeys.CreateOutput) *types.PersonalAPIKeySecretResp {
	return &types.PersonalAPIKeySecretResp{Key: keyItemFromView(&out.Key), Secret: out.Secret}
}
