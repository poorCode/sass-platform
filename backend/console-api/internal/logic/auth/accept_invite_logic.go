// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package auth

import (
	"context"
	"time"

	sessionauth "github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
	"github.com/poorCode/sass-platform/backend/internal/httpmw"

	"github.com/zeromicro/go-zero/core/logx"
)

type AcceptInviteLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

func NewAcceptInviteLogic(ctx context.Context, svcCtx *svc.ServiceContext) *AcceptInviteLogic {
	return &AcceptInviteLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// AcceptInvite accepts an invitation. A new account sets a password, is
// logged in, and the session cookie is queued on the request jar for the
// handler to write. An existing account must already be logged in: the
// handler stores the raw session cookie in ctx (WithRawSessionCookie); the
// session is then switched to the joined org.
func (l *AcceptInviteLogic) AcceptInvite(req *types.AcceptInviteReq) (resp *types.SessionResp, err error) {
	info := httpmw.ClientInfoFromContext(l.ctx)
	in := sessionauth.AcceptInviteInput{
		Token: req.Token, Password: req.Password, IP: info.IP, UserAgent: info.UserAgent,
	}
	if raw := sessionauth.RawSessionCookieFromContext(l.ctx); raw != "" {
		if sess, aerr := l.svcCtx.Auth.Authenticate(l.ctx, raw); aerr == nil {
			in.ExistingSession = sess
		}
	}
	out, err := l.svcCtx.Auth.AcceptInvite(l.ctx, in)
	if err != nil {
		return nil, err
	}
	if out.Session != nil {
		sessionauth.CookieJarFromContext(l.ctx).Add(sessionauth.SessionCookieFor(out.Session, l.svcCtx.Config.Auth.CookieSecure))
	}

	// Build the response view from the current session (new or switched).
	var view *sessionauth.Session
	if out.Session != nil {
		view, err = l.svcCtx.Auth.Authenticate(l.ctx, out.Session.Token)
	} else {
		view, err = l.svcCtx.Auth.Authenticate(l.ctx, sessionauth.RawSessionCookieFromContext(l.ctx))
	}
	if err != nil {
		return nil, err
	}
	orgs := make([]types.OrgSummary, len(out.Orgs))
	for i, o := range out.Orgs {
		orgs[i] = types.OrgSummary{ID: o.ID, Name: o.Name, Role: o.Role}
	}
	return &types.SessionResp{
		User:       types.UserItem{ID: out.User.ID, Email: out.User.Email, Status: out.User.Status},
		CurrentOrg: types.OrgItem{ID: view.CurrentOrgID, Name: view.OrgName, Status: view.OrgStatus, CreatedAt: view.OrgCreatedAt.UTC().Format(time.RFC3339)},
		Role:       view.Role,
		CSRFToken:  out.CSRFToken,
		Orgs:       orgs,
	}, nil
}
