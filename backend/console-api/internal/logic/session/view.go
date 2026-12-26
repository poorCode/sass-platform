package session

import (
	"time"

	sessionauth "github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
)

// sessionRespFromView maps a validated session + org list to the generated
// SessionResp type shared by GET /session and accept-invite.
func sessionRespFromView(sess *sessionauth.Session, csrf string, orgs []sessionauth.OrgMembership) *types.SessionResp {
	out := make([]types.OrgSummary, len(orgs))
	for i, o := range orgs {
		out[i] = types.OrgSummary{ID: o.ID, Name: o.Name, Role: o.Role}
	}
	return &types.SessionResp{
		User:       types.UserItem{ID: sess.UserID, Email: sess.Email, Status: sess.UserStatus},
		CurrentOrg: types.OrgItem{ID: sess.CurrentOrgID, Name: sess.OrgName, Status: sess.OrgStatus, CreatedAt: sess.OrgCreatedAt.UTC().Format(time.RFC3339)},
		Role:       sess.Role,
		CSRFToken:  csrf,
		Orgs:       out,
	}
}
