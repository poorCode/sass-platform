package logic

import (
	"context"

	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/httpmw"
	opsauth "github.com/poorCode/sass-platform/backend/ops-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/ops"
)

// ActorFromContext builds the ops actor for the authenticated request from
// the validated session and client info put in ctx by the middleware. It
// returns 401 unauthenticated when no session is present.
func ActorFromContext(ctx context.Context) (ops.Actor, error) {
	sess := opsauth.SessionFromContext(ctx)
	if sess == nil {
		return ops.Actor{}, apperror.Unauthenticated()
	}
	info := httpmw.ClientInfoFromContext(ctx)
	return ops.Actor{OpsUserID: sess.OpsUserID, IP: info.IP, UserAgent: info.UserAgent}, nil
}
