package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/apikey"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/audit"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/password"
	"github.com/poorCode/sass-platform/backend/internal/sessionstore"
	"github.com/poorCode/sass-platform/backend/internal/tenant"
	"github.com/poorCode/sass-platform/backend/internal/token"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// Config is the auth service configuration (mirrors config.AuthConf; the
// cookie/origin settings are read by the http/middleware layers directly).
type Config struct {
	SessionSecret         string
	IdleTTL               time.Duration
	AbsoluteTTL           time.Duration
	LoginMaxFailures      int
	LoginWindow           time.Duration
	ResetPasswordMaxPerIP int
	// LoginSuccessHook and LoginFailureHook, when set, count login outcomes
	// (console_login_successes_total / console_login_failures_total,
	// observability.md §3.4). Failures count every 401 invalid_credentials
	// rejection; blocklisted 429 attempts are not counted again.
	LoginSuccessHook func()
	LoginFailureHook func()
	// SessionFallbackHook, when set, is called whenever session validation
	// misses or cannot read the Redis snapshot and reloads from PostgreSQL
	// (console_session_redis_fallbacks_total).
	SessionFallbackHook func()
}

// User is the public user view.
type User struct {
	ID     string
	Email  string
	Status string
}

// Org is the public organization view.
type Org struct {
	ID        string
	Name      string
	Status    string
	CreatedAt time.Time
}

// OrgMembership is a user's org membership summary (role included).
type OrgMembership struct {
	ID   string
	Name string
	Role string
}

// LoginInput is the input of Login.
type LoginInput struct {
	Email     string
	Password  string
	IP        string
	UserAgent string
}

// LoginOutput is the response of a successful login plus the new session.
type LoginOutput struct {
	User         User
	Orgs         []OrgMembership
	CurrentOrgID string
	CSRFToken    string
	// Session carries the plaintext token for the Set-Cookie header (never
	// stored or logged).
	Session *SessionToken
}

// SessionToken is the newly created session's plaintext token and metadata
// (the shared sessionstore.Token).
type SessionToken = sessionstore.Token

// ChangePasswordInput is the input of ChangePassword.
type ChangePasswordInput struct {
	CurrentPassword string
	NewPassword     string
	IP              string
	UserAgent       string
}

// ResetPasswordInput is the input of ResetPassword.
type ResetPasswordInput struct {
	Token       string
	NewPassword string
	IP          string
	UserAgent   string
}

// SwitchOrgOutput is the response of SwitchOrg.
type SwitchOrgOutput struct {
	CurrentOrgID string
	Role         string
}

// Service implements the console auth/session business logic.
type Service struct {
	db    *sql.DB
	rds   *redis.Redis
	clk   clock.Clock
	cfg   Config
	audit *audit.Writer
	store *sessionstore.Store
	fail  *sessionstore.FailCounter
	cache *apikey.GatewayCache
}

// loginFailPrefix namespaces the console login-failure counters in Redis.
const loginFailPrefix = "login:fail:"

// NewService creates the auth Service.
func NewService(db *sql.DB, rds *redis.Redis, clk clock.Clock, cfg Config) *Service {
	if clk == nil {
		clk = clock.System{}
	}
	if cfg.IdleTTL <= 0 {
		cfg.IdleTTL = 2 * time.Hour
	}
	if cfg.AbsoluteTTL <= 0 {
		cfg.AbsoluteTTL = 12 * time.Hour
	}
	if cfg.LoginMaxFailures <= 0 {
		cfg.LoginMaxFailures = 10
	}
	if cfg.LoginWindow <= 0 {
		cfg.LoginWindow = 15 * time.Minute
	}
	if cfg.ResetPasswordMaxPerIP <= 0 {
		cfg.ResetPasswordMaxPerIP = 10
	}
	return &Service{
		db:    db,
		rds:   rds,
		clk:   clk,
		cfg:   cfg,
		audit: audit.NewWriterWithNow(db, clk.Now),
		store: sessionstore.New(db, rds, clk, cfg.IdleTTL, consoleSessionSpec(), cfg.SessionFallbackHook),
		fail:  sessionstore.NewFailCounter(rds, loginFailPrefix, cfg.LoginMaxFailures, cfg.LoginWindow),
		cache: apikey.NewGatewayCache(db, rds),
	}
}

// Config returns the effective configuration.
func (s *Service) Config() Config { return s.cfg }

// ---------------------------------------------------------------------------
// Login
// ---------------------------------------------------------------------------

// Login authenticates email+password. Failure counting is per (email, IP):
// after LoginMaxFailures failures within LoginWindow the attempt is rejected
// with 429 too_many_attempts (Retry-After) before checking credentials.
// Successful login clears the counter, creates a session and audits
// login.succeeded.
func (s *Service) Login(ctx context.Context, in LoginInput) (*LoginOutput, error) {
	email := normalizeEmail(in.Email)
	failKey := loginFailKey(email, in.IP)

	if remaining := s.loginBlocked(ctx, failKey); remaining > 0 {
		return nil, apperror.TooManyAttemptsWithRetry(remaining)
	}

	user, err := s.findUserByEmail(ctx, email)
	if err != nil {
		return nil, fmt.Errorf("login: find user: %w", err)
	}
	if user == nil || user.Status != "active" {
		// Unknown email or disabled account: uniform 401, count the failure.
		s.loginFailure()
		if aerr := s.recordLoginFailure(ctx, failKey, email, in); aerr != nil {
			return nil, aerr
		}
		return nil, apperror.InvalidCredentials()
	}
	ok, verifyErr := password.Verify(in.Password, user.PasswordHash)
	if verifyErr != nil || !ok {
		s.loginFailure()
		if aerr := s.recordLoginFailure(ctx, failKey, email, in); aerr != nil {
			return nil, aerr
		}
		return nil, apperror.InvalidCredentials()
	}

	// Active memberships in active orgs: a suspended org prohibits console
	// login (docs/architecture/ops-console.md §4.2, T-OPS-07), and an org
	// suspended later restricts existing sessions to logout + GET /session
	// (docs/api/console-api.md §7).
	orgs, err := s.activeOrgs(ctx, user.ID)
	if err != nil {
		return nil, err
	}
	active := make([]orgRole, 0, len(orgs))
	for _, o := range orgs {
		if o.Status == "active" {
			active = append(active, o)
		}
	}
	if len(active) == 0 {
		s.loginFailure()
		if aerr := s.recordLoginFailure(ctx, failKey, email, in); aerr != nil {
			return nil, aerr
		}
		return nil, apperror.InvalidCredentials()
	}
	// Default org: the most recently visited active org, else the earliest
	// joined active org (console-identity §4).
	current := active[0]
	if user.LastOrgID != "" {
		for _, o := range active {
			if o.ID == user.LastOrgID {
				current = o
				break
			}
		}
	}
	orgs = active

	now := s.clk.Now()
	st, err := s.store.Create(ctx, sessionstore.CreateParams{
		UserID:      user.ID,
		OrgID:       current.ID,
		IP:          in.IP,
		UserAgent:   in.UserAgent,
		Now:         now,
		IdleTTL:     s.cfg.IdleTTL,
		AbsoluteTTL: s.cfg.AbsoluteTTL,
	})
	if err != nil {
		return nil, err
	}

	// Clear the failure counter and update last_login_at.
	s.clearLoginFailures(ctx, failKey)
	if _, err := s.db.ExecContext(ctx, `UPDATE users SET last_login_at = $1, updated_at = $1 WHERE user_id = $2`, now, user.ID); err != nil {
		return nil, fmt.Errorf("login: update last_login_at: %w", err)
	}

	// Audit login.succeeded (single-row write; login has no business
	// transaction). A failed audit write must not be silently dropped: revoke
	// the fresh session and surface the error (audit-and-privacy §1.4).
	scope, serr := tenant.NewScope(current.ID)
	if serr != nil {
		// A scope-construction failure must not silently drop the audit row
		// (audit-and-privacy §1.4: audit failures fail the operation).
		_ = s.store.Revoke(ctx, st.TokenHash)
		return nil, fmt.Errorf("login: audit scope: %w", serr)
	}
	if aerr := s.audit.WriteTenant(ctx, scope, audit.Event{
		Actor: user.ID, Action: "login.succeeded", TargetType: "user", TargetID: user.ID,
		IP: in.IP, UserAgent: in.UserAgent,
	}); aerr != nil {
		_ = s.store.Revoke(ctx, st.TokenHash)
		return nil, aerr
	}

	memberships := make([]OrgMembership, len(orgs))
	for i, o := range orgs {
		memberships[i] = OrgMembership{ID: o.ID, Name: o.Name, Role: o.Role}
	}
	csrf := DeriveCSRF(s.cfg.SessionSecret, st.TokenHash)
	st.CSRF = csrf
	if s.cfg.LoginSuccessHook != nil {
		s.cfg.LoginSuccessHook()
	}
	return &LoginOutput{
		User:         User{ID: user.ID, Email: user.Email, Status: user.Status},
		Orgs:         memberships,
		CurrentOrgID: current.ID,
		CSRFToken:    csrf,
		Session:      st,
	}, nil
}

// ---------------------------------------------------------------------------
// Authenticate (session validation + sliding renewal)
// ---------------------------------------------------------------------------

// Authenticate validates the session token: Redis hot path first, falling back
// to PG when Redis is unavailable (T-AUTH-05). It returns the session with
// sliding idle renewal (idle 2h, absolute 12h). Disabled users and removed
// memberships are rejected immediately; suspended orgs are surfaced through
// OrgStatus (callers map to 403 organization_suspended where applicable).
func (s *Service) Authenticate(ctx context.Context, tokenPlain string) (*Session, error) {
	if tokenPlain == "" {
		return nil, apperror.Unauthenticated()
	}
	hash := token.HashSecret(tokenPlain)
	rec, err := s.store.Validate(ctx, hash)
	if err != nil {
		return nil, err
	}
	sess := &Session{
		SessionID:         rec.SessionID,
		TokenHash:         rec.TokenHash,
		UserID:            rec.UserID,
		Email:             rec.Email,
		UserStatus:        rec.UserStatus,
		CurrentOrgID:      rec.OrgID,
		Role:              rec.Role,
		OrgName:           rec.OrgName,
		OrgStatus:         rec.OrgStatus,
		OrgCreatedAt:      rec.OrgCreatedAt,
		IdleExpiresAt:     rec.IdleExpiresAt,
		AbsoluteExpiresAt: rec.AbsoluteExpiresAt,
		CreatedAt:         rec.CreatedAt,
	}
	sess.CSRFToken = DeriveCSRF(s.cfg.SessionSecret, sess.TokenHash)
	return sess, nil
}

// ---------------------------------------------------------------------------
// Logout
// ---------------------------------------------------------------------------

// Logout revokes the session (marks revoked_at in PG, then removes the Redis
// entry) and audits logout. A failed audit write is returned (never silently
// dropped, audit-and-privacy §1.4).
func (s *Service) Logout(ctx context.Context, tokenPlain string, sess *Session) error {
	hash := token.HashSecret(tokenPlain)
	if err := s.store.Revoke(ctx, hash); err != nil {
		return err
	}
	if sess != nil {
		scope, serr := tenant.NewScope(sess.CurrentOrgID)
		if serr != nil {
			return fmt.Errorf("logout: audit scope: %w", serr)
		}
		if aerr := s.audit.WriteTenant(ctx, scope, audit.Event{
			Actor: sess.UserID, Action: "logout", TargetType: "session", TargetID: sess.SessionID,
		}); aerr != nil {
			return aerr
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// ChangePassword
// ---------------------------------------------------------------------------

// ChangePassword verifies the current password, applies the policy to the new
// one, stores the new hash, revokes ALL sessions of the user, audits
// password.changed and creates a fresh session for the current request
// (docs/api/console-api.md §2.1: "撤销该用户全部会话并重新登录当前会话").
func (s *Service) ChangePassword(ctx context.Context, tokenPlain string, in ChangePasswordInput) (*SessionToken, error) {
	sess, err := s.Authenticate(ctx, tokenPlain)
	if err != nil {
		return nil, err
	}
	user, err := s.findUserByID(ctx, sess.UserID)
	if err != nil {
		return nil, err
	}
	if user == nil {
		return nil, apperror.Unauthenticated()
	}
	ok, verr := password.Verify(in.CurrentPassword, user.PasswordHash)
	if verr != nil || !ok {
		return nil, apperror.InvalidCredentials()
	}
	if err := password.ValidatePolicy(in.NewPassword, user.Email); err != nil {
		return nil, apperror.ValidationFailed("new_password", err.Error())
	}
	hash, err := password.Hash(in.NewPassword)
	if err != nil {
		return nil, err
	}

	now := s.clk.Now()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("change password: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE users SET password_hash = $1, updated_at = $2 WHERE user_id = $3`, hash, now, user.ID); err != nil {
		return nil, fmt.Errorf("change password: update user: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET revoked_at = $1 WHERE user_id = $2 AND revoked_at IS NULL`, now, user.ID); err != nil {
		return nil, fmt.Errorf("change password: revoke sessions: %w", err)
	}
	scope, serr := tenant.NewScope(sess.CurrentOrgID)
	if serr != nil {
		return nil, fmt.Errorf("change password: audit scope: %w", serr)
	}
	if err := s.audit.WriteTenantTx(ctx, tx, scope, audit.Event{
		Actor: user.ID, Action: "password.changed", TargetType: "user", TargetID: user.ID,
		IP: in.IP, UserAgent: in.UserAgent,
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("change password: commit: %w", err)
	}
	// Remove all session Redis entries for this user (best effort: PG
	// revoked_at is authoritative on fallback).
	s.store.DropUserCache(ctx, user.ID)

	// Re-login the current session in the same org.
	st, err := s.store.Create(ctx, sessionstore.CreateParams{
		UserID: user.ID, OrgID: sess.CurrentOrgID, IP: in.IP, UserAgent: in.UserAgent,
		Now: now, IdleTTL: s.cfg.IdleTTL, AbsoluteTTL: s.cfg.AbsoluteTTL,
	})
	if err != nil {
		return nil, err
	}
	st.CSRF = DeriveCSRF(s.cfg.SessionSecret, st.TokenHash)
	return st, nil
}

// ---------------------------------------------------------------------------
// SwitchOrg
// ---------------------------------------------------------------------------

// SwitchOrg switches the session's current organization. The target org must
// have an active membership (and not be suspended/deleted); otherwise 404
// not_found (not leaking org existence). Writes session.org_switched audit.
func (s *Service) SwitchOrg(ctx context.Context, sess *Session, orgID, ip, ua string) (*SwitchOrgOutput, error) {
	if sess == nil {
		return nil, apperror.Unauthenticated()
	}
	var role, status string
	err := s.db.QueryRowContext(ctx, `
		SELECT m.role, o.status FROM memberships m
		JOIN organizations o ON o.id = m.org_id
		WHERE m.user_id = $1 AND m.org_id = $2 AND m.status = 'active' AND m.deleted_at IS NULL
		  AND o.deleted_at IS NULL`, sess.UserID, orgID).Scan(&role, &status)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NotFound()
	}
	if err != nil {
		return nil, fmt.Errorf("switch org: %w", err)
	}
	if status != "active" {
		return nil, apperror.OrganizationSuspended()
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("switch org: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET current_org_id = $1 WHERE session_id = $2`, orgID, sess.SessionID); err != nil {
		return nil, fmt.Errorf("switch org: update session: %w", err)
	}
	scope, serr := tenant.NewScope(orgID)
	if serr != nil {
		return nil, fmt.Errorf("switch org: audit scope: %w", serr)
	}
	if err := s.audit.WriteTenantTx(ctx, tx, scope, audit.Event{
		Actor: sess.UserID, Action: "session.org_switched", TargetType: "organization", TargetID: orgID,
		IP: ip, UserAgent: ua,
	}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("switch org: commit: %w", err)
	}
	// Drop the Redis snapshot so the next request reloads the session with the
	// new current_org_id.
	s.store.DropCache(ctx, sess.TokenHash)
	return &SwitchOrgOutput{CurrentOrgID: orgID, Role: role}, nil
}

// ---------------------------------------------------------------------------
// ResetPassword
// ---------------------------------------------------------------------------

// ResetPassword consumes a one-time reset token (valid, unexpired, unused),
// validates the new password against policy, updates the hash, revokes all
// sessions of that user, marks the token used and audits password_reset.
// Unknown/expired/used tokens all return 400 invalid_request.
func (s *Service) ResetPassword(ctx context.Context, in ResetPasswordInput) error {
	if s.ipRateLimited(ctx, "reset", in.IP) {
		return apperror.TooManyAttemptsWithRetry(60)
	}
	hash := token.HashSecret(in.Token)
	now := s.clk.Now()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("reset password: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var tokenID, userID string
	var expiresAt time.Time
	var usedAt sql.NullTime
	err = tx.QueryRowContext(ctx, `SELECT token_id, user_id, expires_at, used_at FROM password_reset_tokens WHERE token_hash = $1 FOR UPDATE`, hash).
		Scan(&tokenID, &userID, &expiresAt, &usedAt)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (usedAt.Valid || !expiresAt.After(now))) {
		return apperror.InvalidRequest("The reset token is invalid or has expired.")
	}
	if err != nil {
		return fmt.Errorf("reset password: lookup token: %w", err)
	}

	var email string
	if err := tx.QueryRowContext(ctx, `SELECT email FROM users WHERE user_id = $1`, userID).Scan(&email); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return apperror.InvalidRequest("The reset token is invalid or has expired.")
		}
		return fmt.Errorf("reset password: lookup user: %w", err)
	}
	if err := password.ValidatePolicy(in.NewPassword, email); err != nil {
		return apperror.ValidationFailed("new_password", err.Error())
	}
	pwHash, err := password.Hash(in.NewPassword)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE users SET password_hash = $1, updated_at = $2 WHERE user_id = $3`, pwHash, now, userID); err != nil {
		return fmt.Errorf("reset password: update user: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET revoked_at = $1 WHERE user_id = $2 AND revoked_at IS NULL`, now, userID); err != nil {
		return fmt.Errorf("reset password: revoke sessions: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE password_reset_tokens SET used_at = $1 WHERE token_id = $2`, now, tokenID); err != nil {
		return fmt.Errorf("reset password: mark used: %w", err)
	}

	// Audit user.password_reset (actor=system; the endpoint is unauthenticated)
	// in the user's first active org, falling back to any membership org so a
	// reset is always audited (audit-and-privacy §1.4).
	if orgID, ok := auditOrgForUser(ctx, tx, userID); ok {
		scope, serr := tenant.NewScope(orgID)
		if serr != nil {
			return fmt.Errorf("reset password: audit scope: %w", serr)
		}
		if err := s.audit.WriteTenantTx(ctx, tx, scope, audit.Event{
			Actor: "system", Action: "user.password_reset", TargetType: "user", TargetID: userID,
			IP: in.IP, UserAgent: in.UserAgent,
		}); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("reset password: commit: %w", err)
	}
	s.store.DropUserCache(ctx, userID)
	return nil
}

// ---------------------------------------------------------------------------
// Session view (GET /session)
// ---------------------------------------------------------------------------

// SessionView is the data GET /session returns for the current session.
type SessionView struct {
	User       User
	CurrentOrg Org
	Role       string
	CSRFToken  string
	Orgs       []OrgMembership
}

// SessionView loads the current user, current org, role, CSRF token and the
// user's org list for GET /session.
func (s *Service) SessionView(ctx context.Context, sess *Session) (*SessionView, error) {
	if sess == nil {
		return nil, apperror.Unauthenticated()
	}
	orgs, err := s.activeOrgs(ctx, sess.UserID)
	if err != nil {
		return nil, err
	}
	view := &SessionView{
		User:       User{ID: sess.UserID, Email: sess.Email, Status: sess.UserStatus},
		CurrentOrg: Org{ID: sess.CurrentOrgID, Name: sess.OrgName, Status: sess.OrgStatus, CreatedAt: sess.OrgCreatedAt},
		Role:       sess.Role,
		CSRFToken:  sess.CSRFToken,
	}
	for _, o := range orgs {
		view.Orgs = append(view.Orgs, OrgMembership{ID: o.ID, Name: o.Name, Role: o.Role})
	}
	return view, nil
}

// ---------------------------------------------------------------------------
// AcceptInvite (POST /auth/accept-invite)
// ---------------------------------------------------------------------------

// AcceptInviteInput is the input of AcceptInvite.
type AcceptInviteInput struct {
	Token    string
	Password string
	// ExistingSession is the authenticated session when the invitee already has
	// an account (docs/api/console-api.md §2.1: an existing user accepts while
	// logged in). Empty for a new account, which sets Password and logs in.
	ExistingSession *Session
	IP              string
	UserAgent       string
}

// AcceptInviteOutput is the response of AcceptInvite: the authenticated
// session (existing session or newly created one) plus the joined org.
type AcceptInviteOutput struct {
	User         User
	Orgs         []OrgMembership
	CurrentOrgID string
	CSRFToken    string
	Session      *SessionToken
}

// AcceptInvite consumes a one-time invitation token. If the invited email has
// no account yet, Password is required: the account is created (validated
// against policy), verified, the invitation accepted (membership created) and
// a session is issued. If the account already exists, the caller must be
// logged in as that account (ExistingSession); the invitation is accepted for
// the existing user and the session switches to the new org.
// Invalid/expired/revoked/used tokens are 409 invite_expired (docs/api/console-api.md §5).
func (s *Service) AcceptInvite(ctx context.Context, in AcceptInviteInput) (*AcceptInviteOutput, error) {
	tokenHash := token.HashSecret(in.Token)
	now := s.clk.Now()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("accept invite: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var invID, orgID, email, role, status string
	var expiresAt time.Time
	err = tx.QueryRowContext(ctx, `SELECT inv_id, org_id, email, role, status, expires_at FROM invitations WHERE token_hash = $1 FOR UPDATE`, tokenHash).
		Scan(&invID, &orgID, &email, &role, &status, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.New("invite_expired", "The invitation is invalid or has expired.")
	}
	if err != nil {
		return nil, fmt.Errorf("accept invite: lookup: %w", err)
	}
	if status != "pending" || !expiresAt.After(now) {
		return nil, apperror.New("invite_expired", "The invitation has expired or was revoked.")
	}

	// Existing account path: must be logged in as the invited email.
	var existingUserID string
	rerr := tx.QueryRowContext(ctx, `SELECT user_id FROM users WHERE email = $1 AND deleted_at IS NULL`, email).Scan(&existingUserID)
	hasAccount := rerr == nil
	if rerr != nil && !errors.Is(rerr, sql.ErrNoRows) {
		return nil, fmt.Errorf("accept invite: lookup user: %w", rerr)
	}

	var userID string
	var newSessionUserID, currentOrg string
	switch {
	case hasAccount:
		if in.ExistingSession == nil {
			// An existing account must be logged in before accepting.
			return nil, apperror.Unauthenticated()
		}
		if strings.ToLower(in.ExistingSession.Email) != strings.ToLower(email) {
			return nil, apperror.InvalidCredentials()
		}
		userID = existingUserID
		currentOrg = in.ExistingSession.CurrentOrgID
	default:
		// New account: password is required and must satisfy the policy.
		if in.Password == "" {
			return nil, apperror.ValidationFailed("password", "password is required to create an account")
		}
		if err := password.ValidatePolicy(in.Password, email); err != nil {
			return nil, apperror.ValidationFailed("password", err.Error())
		}
		pwHash, herr := password.Hash(in.Password)
		if herr != nil {
			return nil, herr
		}
		userID = ids.Real("usr_")
		if _, err := tx.ExecContext(ctx, `INSERT INTO users (user_id, email, password_hash, status, email_verified_at, created_at, updated_at)
			VALUES ($1, $2, $3, 'active', $4, $4, $4)`, userID, email, pwHash, now); err != nil {
			return nil, fmt.Errorf("accept invite: create user: %w", err)
		}
		newSessionUserID = userID
	}

	// Create/reactivate the membership (unique (user_id, org_id); a removed
	// membership is restored to active).
	var memID string
	merr := tx.QueryRowContext(ctx, `SELECT mem_id FROM memberships WHERE user_id = $1 AND org_id = $2`, userID, orgID).Scan(&memID)
	if errors.Is(merr, sql.ErrNoRows) {
		memID = ids.Real("mem_")
		if _, err := tx.ExecContext(ctx, `INSERT INTO memberships (mem_id, user_id, org_id, role, status, joined_at, updated_at)
			VALUES ($1, $2, $3, $4, 'active', $5, $5)`, memID, userID, orgID, role, now); err != nil {
			return nil, fmt.Errorf("accept invite: create membership: %w", err)
		}
	} else if merr == nil {
		if _, err := tx.ExecContext(ctx, `UPDATE memberships SET role = $1, status = 'active', updated_at = $2, deleted_at = NULL WHERE mem_id = $3`, role, now, memID); err != nil {
			return nil, fmt.Errorf("accept invite: reactivate membership: %w", err)
		}
	} else {
		return nil, fmt.Errorf("accept invite: lookup membership: %w", merr)
	}

	// Mark the invitation accepted.
	if _, err := tx.ExecContext(ctx, `UPDATE invitations SET status = 'accepted', accepted_at = $1, updated_at = $1 WHERE inv_id = $2`, now, invID); err != nil {
		return nil, fmt.Errorf("accept invite: mark accepted: %w", err)
	}

	// Audit invitation.accepted (in the joined org).
	scope, serr := tenant.NewScope(orgID)
	if serr != nil {
		return nil, fmt.Errorf("accept invite: audit scope: %w", serr)
	}
	if err := s.audit.WriteTenantTx(ctx, tx, scope, audit.Event{
		Actor: userID, Action: "invitation.accepted", TargetType: "invitation", TargetID: invID,
		After: map[string]any{"email": email, "role": role, "status": "accepted"},
		IP:    in.IP, UserAgent: in.UserAgent,
	}); err != nil {
		return nil, err
	}

	// Session handling, inside the same transaction: a new account's session
	// is created and last_login_at updated atomically with the invitation
	// acceptance; an existing account's session switches to the joined org.
	var st *SessionToken
	if hasAccount {
		if in.ExistingSession != nil {
			if _, err := tx.ExecContext(ctx, `UPDATE sessions SET current_org_id = $1 WHERE session_id = $2`, orgID, in.ExistingSession.SessionID); err != nil {
				return nil, fmt.Errorf("accept invite: switch org: %w", err)
			}
			currentOrg = orgID
		}
	} else {
		st, err = s.store.CreateTx(ctx, tx, sessionstore.CreateParams{
			UserID: newSessionUserID, OrgID: orgID, IP: in.IP, UserAgent: in.UserAgent,
			Now: now, IdleTTL: s.cfg.IdleTTL, AbsoluteTTL: s.cfg.AbsoluteTTL,
		})
		if err != nil {
			return nil, err
		}
		st.CSRF = DeriveCSRF(s.cfg.SessionSecret, st.TokenHash)
		if _, err := tx.ExecContext(ctx, `UPDATE users SET last_login_at = $1 WHERE user_id = $2`, now, newSessionUserID); err != nil {
			return nil, fmt.Errorf("accept invite: last_login_at: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("accept invite: commit: %w", err)
	}
	if hasAccount && in.ExistingSession != nil {
		s.store.DropCache(ctx, in.ExistingSession.TokenHash)
	}
	// Re-accepting an invitation reactivates a removed Membership; the
	// member's Personal API Key becomes usable again, so evict any stale
	// gateway auth-cache entry written while the membership was inactive
	// (ADR-0023, data-plane-gateway §2).
	s.invalidatePersonalKeyAuthCache(ctx, orgID, userID)

	// Build the response view from the (new) session / existing session.
	orgs, err := s.activeOrgs(ctx, userID)
	if err != nil {
		return nil, err
	}
	memberships := make([]OrgMembership, len(orgs))
	for i, o := range orgs {
		memberships[i] = OrgMembership{ID: o.ID, Name: o.Name, Role: o.Role}
	}
	var emailForView string
	if u, uerr := s.findUserByID(ctx, userID); uerr == nil && u != nil {
		emailForView = u.Email
	}
	if st != nil {
		currentOrg = orgID
	}
	return &AcceptInviteOutput{
		User:         User{ID: userID, Email: emailForView, Status: "active"},
		Orgs:         memberships,
		CurrentOrgID: currentOrg,
		CSRFToken:    authCSRF(s.cfg.SessionSecret, st, in.ExistingSession),
		Session:      st,
	}, nil
}

func authCSRF(secret string, st *SessionToken, existing *Session) string {
	if st != nil {
		return DeriveCSRF(secret, st.TokenHash)
	}
	if existing != nil {
		return existing.CSRFToken
	}
	return ""
}

// ---------------------------------------------------------------------------
// Data access helpers
// ---------------------------------------------------------------------------

type userRow struct {
	ID           string
	Email        string
	Status       string
	PasswordHash string
	LastOrgID    string
}

func (s *Service) findUserByEmail(ctx context.Context, email string) (*userRow, error) {
	var u userRow
	var lastOrg sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT user_id, email, status, password_hash FROM users WHERE email = $1 AND deleted_at IS NULL`, email).
		Scan(&u.ID, &u.Email, &u.Status, &u.PasswordHash)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	_ = s.db.QueryRowContext(ctx, `SELECT current_org_id FROM sessions WHERE user_id = $1 AND current_org_id IS NOT NULL ORDER BY last_seen_at DESC LIMIT 1`, u.ID).Scan(&lastOrg)
	if lastOrg.Valid {
		u.LastOrgID = lastOrg.String
	}
	return &u, nil
}

func (s *Service) findUserByID(ctx context.Context, userID string) (*userRow, error) {
	var u userRow
	err := s.db.QueryRowContext(ctx, `SELECT user_id, email, status, password_hash FROM users WHERE user_id = $1 AND deleted_at IS NULL`, userID).
		Scan(&u.ID, &u.Email, &u.Status, &u.PasswordHash)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

type orgRole struct {
	ID     string
	Name   string
	Role   string
	Status string
}

// activeOrgs returns the user's active memberships (including memberships in
// suspended orgs: login is allowed for them per docs/api/console-api.md §7,
// and the API rejects everything but logout and GET /session with 403
// organization_suspended). Ordered by joined_at ascending so the earliest
// joined org is the login default when no recent org is known.
func (s *Service) activeOrgs(ctx context.Context, userID string) ([]orgRole, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT o.id, o.name, m.role, o.status FROM memberships m
		JOIN organizations o ON o.id = m.org_id
		WHERE m.user_id = $1 AND m.status = 'active' AND m.deleted_at IS NULL
		  AND o.deleted_at IS NULL AND o.status <> 'deleted'
		ORDER BY m.joined_at ASC, o.id ASC`, userID)
	if err != nil {
		return nil, fmt.Errorf("login: load orgs: %w", err)
	}
	defer rows.Close()
	var out []orgRole
	for rows.Next() {
		var o orgRole
		if err := rows.Scan(&o.ID, &o.Name, &o.Role, &o.Status); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// auditOrgForUser returns the org to attribute an unauthenticated user-level
// audit event to: the first active membership, else any membership.
func auditOrgForUser(ctx context.Context, tx *sql.Tx, userID string) (string, bool) {
	var orgID string
	err := tx.QueryRowContext(ctx, `SELECT org_id FROM memberships WHERE user_id = $1 AND deleted_at IS NULL
		ORDER BY (status = 'active') DESC, joined_at LIMIT 1`, userID).Scan(&orgID)
	return orgID, err == nil
}

func normalizeEmail(e string) string {
	return strings.ToLower(strings.TrimSpace(e))
}

// ---------------------------------------------------------------------------
// Login failure counter (shared sessionstore.FailCounter)
// ---------------------------------------------------------------------------

func loginFailKey(email, ip string) string {
	return loginFailPrefix + email + ":" + ip
}

func (s *Service) loginBlocked(ctx context.Context, key string) int {
	return s.fail.Blocked(ctx, key)
}

func (s *Service) loginFailure() {
	if s.cfg.LoginFailureHook != nil {
		s.cfg.LoginFailureHook()
	}
}

func (s *Service) recordLoginFailure(ctx context.Context, key, email string, in LoginInput) error {
	// Audit login.failed (no before/after). Written only when the email maps to
	// an existing user/org (audit_events.org_id is NOT NULL); unknown emails
	// have no tenant row to attribute, so only the log line and counter apply.
	s.fail.RecordFailure(ctx, key)
	u, err := s.findUserByEmail(ctx, email)
	if err != nil || u == nil {
		return nil
	}
	orgs, err := s.activeOrgs(ctx, u.ID)
	if err != nil || len(orgs) == 0 {
		return nil
	}
	scope, serr := tenant.NewScope(orgs[0].ID)
	if serr != nil {
		return fmt.Errorf("login failed: audit scope: %w", serr)
	}
	// A failed audit write is returned, not silently dropped
	// (audit-and-privacy §1.4).
	return s.audit.WriteTenant(ctx, scope, audit.Event{
		Actor: u.ID, Action: "login.failed", TargetType: "user", TargetID: u.ID,
		IP: in.IP, UserAgent: in.UserAgent,
	})
}

func (s *Service) clearLoginFailures(ctx context.Context, key string) {
	s.fail.Clear(ctx, key)
}

// ipRateLimited is a simple fixed-window IP counter for unauthenticated
// endpoints (reset-password). Fail-open when Redis is unavailable.
func (s *Service) ipRateLimited(ctx context.Context, scope, ip string) bool {
	if s.rds == nil || ip == "" {
		return false
	}
	key := "ratelimit:" + scope + ":ip:" + ip
	n, err := s.rds.IncrCtx(ctx, key)
	if err != nil {
		return false
	}
	if n == 1 {
		window := int(s.cfg.LoginWindow.Seconds())
		if window < 1 {
			window = 1
		}
		_ = s.rds.ExpireCtx(ctx, key, window)
	}
	return n > int64(s.cfg.ResetPasswordMaxPerIP)
}

// invalidatePersonalKeyAuthCache deletes the gateway auth-cache entries of
// every Personal API Key of (orgID, userID). Called after membership
// re-activation so the gateway sees the active membership immediately; errors
// are logged by the shared apikey helper.
func (s *Service) invalidatePersonalKeyAuthCache(ctx context.Context, orgID, userID string) {
	scope, err := tenant.NewScope(orgID)
	if err != nil {
		return
	}
	s.cache.InvalidateMember(ctx, scope, userID)
}

// consoleSessionSpec is the sessionstore.Spec of the console identity: its
// own sessions table (with current_org_id), live authorization state (user
// status + active membership role, forcing a switch to another active org
// when the current membership is gone; console-identity §4) and the full
// reload query used on a Redis miss.
func consoleSessionSpec() sessionstore.Spec {
	return sessionstore.Spec{
		Table:          "sessions",
		UserColumn:     "user_id",
		HasOrgColumn:   true,
		RedisPrefix:    "session:",
		DefaultIdleTTL: 2 * time.Hour,
		LoadLive:       consoleLoadLive,
		LoadFull:       consoleLoadFull,
	}
}

// consoleLoadLive loads the live authorization state for a cached console
// session snapshot: the user's status and the active membership role in the
// snapshot's current org. A missing membership triggers a forced switch to
// another active membership (console-identity §4) and returns the new org id;
// with no active membership left the session is no longer valid (nil, nil).
func consoleLoadLive(ctx context.Context, st *sessionstore.Store, _ string, cached *sessionstore.Record) (*sessionstore.Live, error) {
	var email, userStatus string
	var orgName, orgStatus, role sql.NullString
	var orgCreated sql.NullTime
	err := st.DB().QueryRowContext(ctx, `
		SELECT u.email, u.status, o.name, o.status, o.created_at, m.role
		FROM users u
		LEFT JOIN organizations o ON o.id = $2
		LEFT JOIN memberships m ON m.user_id = u.user_id AND m.org_id = $2 AND m.status = 'active' AND m.deleted_at IS NULL
		WHERE u.user_id = $1`, cached.UserID, cached.OrgID).
		Scan(&email, &userStatus, &orgName, &orgStatus, &orgCreated, &role)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("session: load state: %w", err)
	}
	if userStatus != "active" {
		return nil, nil
	}
	if !role.Valid || !orgName.Valid || !orgStatus.Valid {
		// Current membership gone: force switch to another active membership
		// (and active org) if one exists, else the session is invalid.
		newOrgID, forced, ferr := forceSwitchOrg(ctx, st, cached.SessionID, cached.UserID)
		if ferr != nil {
			return nil, ferr
		}
		if !forced {
			return nil, nil
		}
		return consoleLoadLive(ctx, st, "", &sessionstore.Record{UserID: cached.UserID, OrgID: newOrgID})
	}
	live := &sessionstore.Live{
		Email: email, UserStatus: userStatus,
		OrgID: cached.OrgID, OrgName: orgName.String, OrgStatus: orgStatus.String, Role: role.String,
	}
	if orgCreated.Valid {
		live.OrgCreatedAt = orgCreated.Time
	}
	return live, nil
}

// forceSwitchOrg moves the session to the user's earliest active membership in
// an active org. It reports whether a switch happened.
func forceSwitchOrg(ctx context.Context, st *sessionstore.Store, sessionID, userID string) (string, bool, error) {
	var newOrgID string
	err := st.DB().QueryRowContext(ctx, `
		SELECT m.org_id FROM memberships m
		JOIN organizations o ON o.id = m.org_id
		WHERE m.user_id = $1 AND m.status = 'active' AND m.deleted_at IS NULL
		  AND o.deleted_at IS NULL AND o.status = 'active'
		ORDER BY m.joined_at ASC, m.org_id ASC LIMIT 1`, userID).Scan(&newOrgID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("session: force switch: %w", err)
	}
	if err := st.SetCurrentOrg(ctx, sessionID, newOrgID); err != nil {
		return "", false, err
	}
	return newOrgID, true, nil
}

// consoleLoadFull reloads the full console session row from PostgreSQL on a
// cache miss, with the live membership role in its current org. When the
// current membership is gone it forces a switch to another active org and
// reports Retry so the store reloads the updated row.
func consoleLoadFull(ctx context.Context, st *sessionstore.Store, hash string) (*sessionstore.Full, error) {
	var (
		f                        sessionstore.Full
		rev                      sql.NullTime
		orgName, orgStatus, role sql.NullString
		orgCreated               sql.NullTime
	)
	err := st.DB().QueryRowContext(ctx, `
		SELECT s.session_id, s.user_id, u.email, u.status,
		       s.current_org_id, o.name, o.status, o.created_at, m.role,
		       s.created_at, s.idle_expires_at, s.absolute_expires_at, s.revoked_at
		FROM sessions s
		JOIN users u ON u.user_id = s.user_id
		LEFT JOIN organizations o ON o.id = s.current_org_id
		LEFT JOIN memberships m ON m.user_id = s.user_id AND m.org_id = s.current_org_id AND m.status = 'active' AND m.deleted_at IS NULL
		WHERE s.token_hash = $1`, hash).
		Scan(&f.SessionID, &f.UserID, &f.Email, &f.UserStatus,
			&f.OrgID, &orgName, &orgStatus, &orgCreated, &role,
			&f.CreatedAt, &f.IdleExpiresAt, &f.AbsoluteExpiresAt, &rev)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("session: validate: %w", err)
	}
	f.OrgName, f.OrgStatus = orgName.String, orgStatus.String
	if orgCreated.Valid {
		f.OrgCreatedAt = orgCreated.Time
	}
	f.Role = role.String
	f.Revoked = rev.Valid
	if f.Revoked || f.UserStatus != "active" {
		return &f, nil
	}
	if !role.Valid || !orgName.Valid || !orgStatus.Valid {
		newOrgID, forced, ferr := forceSwitchOrg(ctx, st, f.SessionID, f.UserID)
		if ferr != nil {
			return nil, ferr
		}
		if !forced {
			f.Revoked = true
			return &f, nil
		}
		f.OrgID = newOrgID
		f.Retry = true
		return &f, nil
	}
	return &f, nil
}
