package org

import (
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/org"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
)

func orgItemFromView(o *org.Org) *types.OrgItem {
	return &types.OrgItem{
		ID:        o.ID,
		Name:      o.Name,
		Status:    o.Status,
		CreatedAt: o.CreatedAt.UTC().Format(time.RFC3339),
	}
}

func memberItemFromView(m *org.Member) types.MemberItem {
	item := types.MemberItem{
		ID:       m.ID,
		UserID:   m.UserID,
		Email:    m.Email,
		Role:     m.Role,
		Status:   m.Status,
		JoinedAt: m.JoinedAt.UTC().Format(time.RFC3339),
	}
	if m.LastLoginAt != nil {
		s := m.LastLoginAt.UTC().Format(time.RFC3339)
		item.LastLoginAt = &s
	}
	if m.PersonalQuota != nil {
		item.PersonalQuota = &types.PersonalQuotaItem{
			MonthlyPTMicro: m.PersonalQuota.MonthlyPTMicro,
			UsedPTMicro:    m.PersonalQuota.UsedPTMicro,
			Source:         m.PersonalQuota.Source,
		}
	}
	if m.PendingQuotaRequest != nil {
		item.PendingQuotaRequest = &types.PendingQuotaRequestItem{
			RequestID:        m.PendingQuotaRequest.RequestID,
			RequestedPTMicro: m.PendingQuotaRequest.RequestedPTMicro,
			CreatedAt:        m.PendingQuotaRequest.CreatedAt.UTC().Format(time.RFC3339),
		}
	}
	return item
}

func invitationItemFromView(inv org.Invitation) types.InvitationItem {
	return types.InvitationItem{
		ID:        inv.ID,
		Email:     inv.Email,
		Role:      inv.Role,
		Status:    inv.Status,
		ExpiresAt: inv.ExpiresAt.UTC().Format(time.RFC3339),
		InvitedBy: inv.InvitedBy,
		CreatedAt: inv.CreatedAt.UTC().Format(time.RFC3339),
	}
}

func invitationCreatedFromView(out *org.CreateInvitationOutput) *types.InvitationCreatedResp {
	return &types.InvitationCreatedResp{
		Invitation: invitationItemFromView(out.Invitation),
		InviteLink: out.InviteLink,
		Token:      out.Token,
	}
}
