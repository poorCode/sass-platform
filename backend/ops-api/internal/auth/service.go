package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/audit"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/password"
	"github.com/poorCode/sass-platform/backend/internal/sessionstore"
	"github.com/poorCode/sass-platform/backend/internal/token"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// Config is the ops auth service configuration (mirrors config.AuthConf).
type Config struct {
	SessionSecret    string
	IdleTTL          time.Duration
	AbsoluteTTL      time.Duration
	LoginMaxFailures int
	LoginWindow      time.Duration
	// LoginSuccessHook, LoginFailureHook and SessionFallbackHook, when set,
	// feed the control-plane metrics (observability.md §3.4); failures count
	// every 401 invalid_credentials rejection (not blocklisted 429s).
	LoginSuccessHook    func()
	LoginFailureHook    func()
	SessionFallbackHook func()
}

// User is the public ops user view.
type User struct {
	ID    string
	Email string
}

// LoginInput is the input of Login.
type LoginInput struct {
	Email     string
	Password  string
	IP        string
	UserAgent string
}

// LoginOutput is the response of a successful ops login plus the new session.
type LoginOutput struct {
	User      User
	CSRFToken string
	Session   *SessionToken
}

// SessionToken is the newly created session's plaintext token and metadata
// (the shared sessionstore.Token).
type SessionToken = sessionstore.Token

// Service implements the ops auth/session business logic
// (docs/architecture/ops-console.md §3.3, ADR-0020).
type Service struct {
	db    *sql.DB
	rds   *redis.Redis
	clk   clock.Clock
	cfg   Config
	audit *audit.Writer
	store *sessionstore.Store
	fail  *sessionstore.FailCounter
}

// loginFailPrefix namespaces the ops login-failure counters in Redis.
const loginFailPrefix = "ops_login:fail:"

// NewService creates the ops auth Service. Zero config fields take the ops
// defaults: idle 30m, absolute 8h, 10 failures per 15m.
func NewService(db *sql.DB, rds *redis.Redis, clk clock.Clock, cfg Config) *Service {
	if clk == nil {
		clk = clock.System{}
	}
	if cfg.IdleTTL <= 0 {
		cfg.IdleTTL = 30 * time.Minute
	}
	if cfg.AbsoluteTTL <= 0 {
		cfg.AbsoluteTTL = 8 * time.Hour
	}
	if cfg.LoginMaxFailures <= 0 {
		cfg.LoginMaxFailures = 10
	}
	if cfg.LoginWindow <= 0 {
		cfg.LoginWindow = 15 * time.Minute
	}
	return &Service{
		db:    db,
		rds:   rds,
		clk:   clk,
		cfg:   cfg,
		audit: audit.NewWriterWithNow(db, clk.Now),
		store: sessionstore.New(db, rds, clk, cfg.IdleTTL, opsSessionSpec(), cfg.SessionFallbackHook),
		fail:  sessionstore.NewFailCounter(rds, loginFailPrefix, cfg.LoginMaxFailures, cfg.LoginWindow),
	}
}

// Config returns the effective configuration.
func (s *Service) Config() Config { return s.cfg }

// ---------------------------------------------------------------------------
// Login
// ---------------------------------------------------------------------------

// Login authenticates ops email+password (ops-console §3.3). Failure counting
// is per (email, IP): after LoginMaxFailures failures within LoginWindow the
// attempt is rejected with 429 too_many_attempts (Retry-After) before checking
// credentials. Unknown email, wrong password and disabled account all return
// the uniform 401 invalid_credentials. Successful login clears the counter,
// creates an ops session and writes login.succeeded to ops_audit_events.
func (s *Service) Login(ctx context.Context, in LoginInput) (*LoginOutput, error) {
	email := normalizeEmail(in.Email)
	failKey := loginFailKey(email, in.IP)

	if remaining := s.loginBlocked(ctx, failKey); remaining > 0 {
		return nil, apperror.TooManyAttemptsWithRetry(remaining)
	}

	user, err := s.findUserByEmail(ctx, email)
	if err != nil {
		return nil, fmt.Errorf("ops login: find user: %w", err)
	}
	if user == nil || user.Status != "active" {
		s.loginFailure()
		s.recordLoginFailure(ctx, failKey, email, in)
		return nil, apperror.InvalidCredentials()
	}
	ok, verifyErr := password.Verify(in.Password, user.PasswordHash)
	if verifyErr != nil || !ok {
		s.loginFailure()
		s.recordLoginFailure(ctx, failKey, email, in)
		return nil, apperror.InvalidCredentials()
	}

	now := s.clk.Now()
	st, err := s.store.Create(ctx, sessionstore.CreateParams{
		UserID:      user.ID,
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
	if _, err := s.db.ExecContext(ctx, `UPDATE ops_users SET last_login_at = $1, updated_at = $1 WHERE ops_user_id = $2`, now, user.ID); err != nil {
		return nil, fmt.Errorf("ops login: update last_login_at: %w", err)
	}

	// Audit login.succeeded in ops_audit_events (single-row write; login has no
	// business transaction). A failed audit write revokes the fresh session and
	// surfaces the error (audit-and-privacy §1.4).
	if aerr := s.audit.WriteOps(ctx, audit.Event{
		Actor: user.ID, Action: "login.succeeded", TargetType: "ops_user", TargetID: user.ID,
		IP: in.IP, UserAgent: in.UserAgent,
	}); aerr != nil {
		_ = s.store.Revoke(ctx, st.TokenHash)
		return nil, aerr
	}

	csrf := DeriveCSRF(s.cfg.SessionSecret, st.TokenHash)
	st.CSRF = csrf
	if s.cfg.LoginSuccessHook != nil {
		s.cfg.LoginSuccessHook()
	}
	return &LoginOutput{
		User:      User{ID: user.ID, Email: user.Email},
		CSRFToken: csrf,
		Session:   st,
	}, nil
}

// ---------------------------------------------------------------------------
// Authenticate (session validation + sliding renewal)
// ---------------------------------------------------------------------------

// Authenticate validates the ops session token: Redis hot path
// (ops_session:<sha256>) first, falling back to PG when Redis is unavailable
// (ops-console §3.3). It returns the session with sliding idle renewal (idle
// 30m, absolute 8h). Disabled ops users are rejected immediately.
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
		OpsUserID:         rec.UserID,
		Email:             rec.Email,
		Status:            rec.UserStatus,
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

// Logout revokes the current ops session (marks revoked_at in PG, then removes
// the Redis entry) and audits logout in ops_audit_events. A nil sess (e.g.
// already expired) is tolerated: the session is still revoked if the token
// hash exists.
func (s *Service) Logout(ctx context.Context, tokenPlain string, sess *Session) error {
	hash := token.HashSecret(tokenPlain)
	if err := s.store.Revoke(ctx, hash); err != nil {
		return err
	}
	if sess != nil {
		if aerr := s.audit.WriteOps(ctx, audit.Event{
			Actor: sess.OpsUserID, Action: "logout", TargetType: "ops_session", TargetID: sess.SessionID,
		}); aerr != nil {
			return aerr
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// RevokeAllSessions (used by opsctl reset-password and user disable)
// ---------------------------------------------------------------------------

// RevokeAllSessions revokes every active ops session of opsUserID in PG and
// drops their Redis snapshots, so revocation is immediate (ops-console §3.3).
func (s *Service) RevokeAllSessions(ctx context.Context, opsUserID string) error {
	hashes, err := s.store.RevokeUser(ctx, opsUserID)
	if err != nil {
		return err
	}
	_ = hashes
	return nil
}

// ---------------------------------------------------------------------------
// Data access helpers
// ---------------------------------------------------------------------------

type userRow struct {
	ID           string
	Email        string
	Status       string
	PasswordHash string
}

func (s *Service) findUserByEmail(ctx context.Context, email string) (*userRow, error) {
	var u userRow
	err := s.db.QueryRowContext(ctx, `SELECT ops_user_id, email, status, password_hash FROM ops_users WHERE email = $1`, email).
		Scan(&u.ID, &u.Email, &u.Status, &u.PasswordHash)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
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

func (s *Service) recordLoginFailure(ctx context.Context, key, email string, in LoginInput) {
	s.fail.RecordFailure(ctx, key)
}

func (s *Service) clearLoginFailures(ctx context.Context, key string) {
	s.fail.Clear(ctx, key)
}

// opsSessionSpec is the sessionstore.Spec of the ops identity: its own
// ops_sessions table (no org context) and ops_users status (ADR-0020). A
// disabled ops user's sessions are revoked on the first validation so
// re-enabling never resurrects them.
func opsSessionSpec() sessionstore.Spec {
	return sessionstore.Spec{
		Table:          "ops_sessions",
		UserColumn:     "ops_user_id",
		HasOrgColumn:   false,
		RedisPrefix:    SessionCachePrefix,
		DefaultIdleTTL: 30 * time.Minute,
		LoadLive:       opsLoadLive,
		LoadFull:       opsLoadFull,
	}
}

// opsLoadLive loads the live authorization state for a cached ops session
// snapshot: the ops user's status and the session row's revoked_at (so logout
// / opsctl revoke take effect immediately in PG even if a Redis snapshot
// lingers). A disabled user's sessions are revoked so re-enabling never
// resurrects them. Returns (nil, nil) when the session is no longer valid.
func opsLoadLive(ctx context.Context, st *sessionstore.Store, hash string, cached *sessionstore.Record) (*sessionstore.Live, error) {
	var email, status string
	var revoked sql.NullTime
	err := st.DB().QueryRowContext(ctx, `
		SELECT u.email, u.status, s.revoked_at
		FROM ops_sessions s
		JOIN ops_users u ON u.ops_user_id = s.ops_user_id
		WHERE s.session_id = $1 AND s.token_hash = $2`, cached.SessionID, hash).
		Scan(&email, &status, &revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("ops session: load state: %w", err)
	}
	if revoked.Valid {
		return nil, nil
	}
	if status != "active" {
		_, _ = st.RevokeUser(ctx, cached.UserID)
		return nil, nil
	}
	return &sessionstore.Live{Email: email, UserStatus: status}, nil
}

// opsLoadFull reloads the full ops session row from PostgreSQL on a cache miss.
func opsLoadFull(ctx context.Context, st *sessionstore.Store, hash string) (*sessionstore.Full, error) {
	var (
		f       sessionstore.Full
		revoked sql.NullTime
	)
	err := st.DB().QueryRowContext(ctx, `
		SELECT s.session_id, s.ops_user_id, u.email, u.status,
		       s.created_at, s.idle_expires_at, s.absolute_expires_at, s.revoked_at
		FROM ops_sessions s
		JOIN ops_users u ON u.ops_user_id = s.ops_user_id
		WHERE s.token_hash = $1`, hash).
		Scan(&f.SessionID, &f.UserID, &f.Email, &f.UserStatus,
			&f.CreatedAt, &f.IdleExpiresAt, &f.AbsoluteExpiresAt, &revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("ops session: validate: %w", err)
	}
	f.Revoked = revoked.Valid
	return &f, nil
}
