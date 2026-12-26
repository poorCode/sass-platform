package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/audit"
	"github.com/poorCode/sass-platform/backend/internal/clientinfo"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/password"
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

// SessionToken is the newly created session's plaintext token and metadata.
type SessionToken struct {
	Token     string
	TokenHash string
	SessionID string
	UserID    string
	CSRF      string
	ExpiresAt time.Time
	// MaxAge is the cookie lifetime in seconds (the absolute TTL).
	MaxAge int
}

// Service implements the ops auth/session business logic
// (docs/architecture/ops-console.md §3.3, ADR-0020).
type Service struct {
	db    *sql.DB
	rds   *redis.Redis
	clk   clock.Clock
	cfg   Config
	audit *audit.Writer
	ssha  *sessionStore
}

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
		ssha:  &sessionStore{rds: rds, db: db, clk: clk, idleTTL: cfg.IdleTTL, fallbackHook: cfg.SessionFallbackHook},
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
	st, err := s.ssha.create(ctx, createSessionParams{
		OpsUserID:   user.ID,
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
		_ = s.ssha.revoke(ctx, st.TokenHash)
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
	sess, err := s.ssha.validate(ctx, hash)
	if err != nil {
		return nil, err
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
	if err := s.ssha.revoke(ctx, hash); err != nil {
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
	hashes, err := s.ssha.revokeUser(ctx, opsUserID)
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
// Login failure counter (Redis INCR + EXPIRE, ops_login:fail:<email>:<ip>)
// ---------------------------------------------------------------------------

func loginFailKey(email, ip string) string {
	return "ops_login:fail:" + email + ":" + ip
}

// loginBlocked returns the remaining Retry-After seconds when the counter has
// reached the limit, or 0.
func (s *Service) loginBlocked(ctx context.Context, key string) int {
	if s.rds == nil {
		return 0
	}
	val, err := s.rds.GetCtx(ctx, key)
	if err != nil || val == "" {
		return 0
	}
	n, _ := strconv.Atoi(val)
	if n < s.cfg.LoginMaxFailures {
		return 0
	}
	ttl, err := s.rds.TtlCtx(ctx, key)
	if err != nil || ttl < 1 {
		ttl = int(s.cfg.LoginWindow.Seconds())
		if ttl < 1 {
			ttl = 1
		}
	}
	return ttl
}

func (s *Service) loginFailure() {
	if s.cfg.LoginFailureHook != nil {
		s.cfg.LoginFailureHook()
	}
}

func (s *Service) recordLoginFailure(ctx context.Context, key, email string, in LoginInput) {
	if s.rds == nil {
		return
	}
	if _, err := s.rds.IncrCtx(ctx, key); err == nil {
		window := int(s.cfg.LoginWindow.Seconds())
		if window < 1 {
			window = 1
		}
		// Fixed window from the first failure: only set a TTL when none exists.
		if ttl, err := s.rds.TtlCtx(ctx, key); err == nil && ttl < 0 {
			_ = s.rds.ExpireCtx(ctx, key, window)
		}
	}
}

func (s *Service) clearLoginFailures(ctx context.Context, key string) {
	if s.rds == nil {
		return
	}
	_, _ = s.rds.DelCtx(ctx, key)
}

// ---------------------------------------------------------------------------
// Session store (Redis hot path + PG authoritative)
// ---------------------------------------------------------------------------

type sessionStore struct {
	rds          *redis.Redis
	db           *sql.DB
	clk          clock.Clock
	idleTTL      time.Duration
	fallbackHook func()
}

func (st *sessionStore) noteFallback() {
	if st.fallbackHook != nil {
		st.fallbackHook()
	}
}

type createSessionParams struct {
	OpsUserID   string
	IP          string
	UserAgent   string
	Now         time.Time
	IdleTTL     time.Duration
	AbsoluteTTL time.Duration
}

// sessionRedisValue is the JSON payload cached in Redis (ops_session:<sha256>).
type sessionRedisValue struct {
	SessionID         string    `json:"session_id"`
	OpsUserID         string    `json:"ops_user_id"`
	CreatedAt         time.Time `json:"created_at"`
	LastSeenAt        time.Time `json:"last_seen_at"`
	IdleExpiresAt     time.Time `json:"idle_expires_at"`
	AbsoluteExpiresAt time.Time `json:"absolute_expires_at"`
}

func sessionKey(hash string) string { return SessionCachePrefix + hash }

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func (st *sessionStore) create(ctx context.Context, p createSessionParams) (*SessionToken, error) {
	return st.createTx(ctx, st.db, p)
}

func (st *sessionStore) createTx(ctx context.Context, q execer, p createSessionParams) (*SessionToken, error) {
	plain, hash := token.GenerateOpaqueToken()
	sessionID := ids.Real("sess_")
	abs := p.Now.Add(p.AbsoluteTTL)
	idle := p.Now.Add(p.IdleTTL)
	ua := clientinfo.TruncateUserAgent(p.UserAgent)

	if _, err := q.ExecContext(ctx, `INSERT INTO ops_sessions
		(session_id, token_hash, ops_user_id, created_at, last_seen_at, idle_expires_at, absolute_expires_at, ip, user_agent)
		VALUES ($1, $2, $3, $4, $4, $5, $6, NULLIF($7, ''), NULLIF($8, ''))`,
		sessionID, hash, p.OpsUserID, p.Now, idle, abs, p.IP, ua); err != nil {
		return nil, fmt.Errorf("ops session: insert: %w", err)
	}

	val := sessionRedisValue{
		SessionID: sessionID, OpsUserID: p.OpsUserID,
		CreatedAt: p.Now, LastSeenAt: p.Now, IdleExpiresAt: idle, AbsoluteExpiresAt: abs,
	}
	st.cache(ctx, hash, val, p.AbsoluteTTL)
	return &SessionToken{
		Token: plain, TokenHash: hash, SessionID: sessionID,
		UserID: p.OpsUserID, ExpiresAt: abs, MaxAge: int(p.AbsoluteTTL.Seconds()),
	}, nil
}

func (st *sessionStore) cache(ctx context.Context, hash string, val sessionRedisValue, ttl time.Duration) {
	if st.rds == nil {
		return
	}
	secs := int(ttl.Seconds())
	if secs < 1 {
		secs = 1
	}
	if b, err := json.Marshal(val); err == nil {
		_ = st.rds.SetexCtx(ctx, sessionKey(hash), string(b), secs)
	}
}

func (st *sessionStore) dropCache(ctx context.Context, hash string) {
	if st.rds == nil {
		return
	}
	_, _ = st.rds.DelCtx(ctx, sessionKey(hash))
}

func (st *sessionStore) revoke(ctx context.Context, hash string) error {
	if _, err := st.db.ExecContext(ctx, `UPDATE ops_sessions SET revoked_at = $1 WHERE token_hash = $2 AND revoked_at IS NULL`, st.clk.Now(), hash); err != nil {
		return fmt.Errorf("ops session: revoke: %w", err)
	}
	st.dropCache(ctx, hash)
	return nil
}

// revokeUser revokes every active session of opsUserID in PG and drops the
// Redis snapshots (immediate revocation for opsctl reset-password / disable).
func (st *sessionStore) revokeUser(ctx context.Context, opsUserID string) ([]string, error) {
	rows, err := st.db.QueryContext(ctx, `UPDATE ops_sessions SET revoked_at = $1 WHERE ops_user_id = $2 AND revoked_at IS NULL RETURNING token_hash`, st.clk.Now(), opsUserID)
	if err != nil {
		return nil, fmt.Errorf("ops session: revoke user: %w", err)
	}
	defer rows.Close()
	var hashes []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, err
		}
		hashes = append(hashes, h)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if st.rds != nil && len(hashes) > 0 {
		keys := make([]string, len(hashes))
		for i, h := range hashes {
			keys[i] = sessionKey(h)
		}
		_, _ = st.rds.DelCtx(ctx, keys...)
	}
	return hashes, nil
}

// validate checks the session. The Redis snapshot (ops_session:<sha256>) is
// the hot-path source for session identity and expiry; one lightweight PG
// query supplies the live ops users.status so disabling an account takes
// effect immediately. On a Redis miss or error the full session is reloaded
// from PG and the snapshot refilled. Sliding renewal updates PG and Redis.
func (st *sessionStore) validate(ctx context.Context, hash string) (*Session, error) {
	now := st.clk.Now()
	cached, looked := st.lookupRedis(ctx, hash)
	if looked && cached == nil {
		return nil, apperror.Unauthenticated()
	}
	if cached != nil {
		if !now.Before(cached.AbsoluteExpiresAt) || !now.Before(cached.IdleExpiresAt) {
			st.dropCache(ctx, hash)
			return nil, apperror.Unauthenticated()
		}
		sess, err := st.loadAuthzState(ctx, cached.SessionID, cached.OpsUserID, hash)
		if err != nil {
			return nil, err
		}
		if sess == nil {
			st.dropCache(ctx, hash)
			return nil, apperror.Unauthenticated()
		}
		sess.SessionID = cached.SessionID
		sess.TokenHash = hash
		sess.OpsUserID = cached.OpsUserID
		sess.CreatedAt = cached.CreatedAt
		sess.IdleExpiresAt = cached.IdleExpiresAt
		sess.AbsoluteExpiresAt = cached.AbsoluteExpiresAt
		return st.renew(ctx, hash, cached, sess, now)
	}

	// Miss / Redis unavailable: reload the full session from PG and count the
	// fallback.
	st.noteFallback()
	var s Session
	var rev sql.NullTime
	err := st.db.QueryRowContext(ctx, `
		SELECT s.session_id, s.token_hash, s.ops_user_id, u.email, u.status,
		       s.created_at, s.idle_expires_at, s.absolute_expires_at, s.revoked_at
		FROM ops_sessions s
		JOIN ops_users u ON u.ops_user_id = s.ops_user_id
		WHERE s.token_hash = $1`, hash).
		Scan(&s.SessionID, &s.TokenHash, &s.OpsUserID, &s.Email, &s.Status,
			&s.CreatedAt, &s.IdleExpiresAt, &s.AbsoluteExpiresAt, &rev)
	if errors.Is(err, sql.ErrNoRows) {
		st.setNegativeCache(ctx, hash)
		return nil, apperror.Unauthenticated()
	}
	if err != nil {
		return nil, fmt.Errorf("ops session: validate: %w", err)
	}
	if rev.Valid || s.Status != "active" {
		st.dropCache(ctx, hash)
		return nil, apperror.Unauthenticated()
	}
	if !now.Before(s.AbsoluteExpiresAt) || !now.Before(s.IdleExpiresAt) {
		st.dropCache(ctx, hash)
		return nil, apperror.Unauthenticated()
	}
	val := sessionRedisValue{
		SessionID: s.SessionID, OpsUserID: s.OpsUserID,
		CreatedAt: s.CreatedAt, LastSeenAt: now, IdleExpiresAt: s.IdleExpiresAt, AbsoluteExpiresAt: s.AbsoluteExpiresAt,
	}
	return st.renew(ctx, hash, &val, &s, now)
}

// loadAuthzState reads the live authorization state for a cached session
// snapshot in one query: the ops user's status and the session row's
// revoked_at (so logout / opsctl revoke take effect immediately in PG even if
// a Redis snapshot lingers). It returns (nil, nil) when the session was
// revoked, the user is gone or the user is disabled. A disabled user's
// sessions are revoked so re-enabling never resurrects them.
func (st *sessionStore) loadAuthzState(ctx context.Context, sessionID, opsUserID, hash string) (*Session, error) {
	var email, status string
	var revoked sql.NullTime
	err := st.db.QueryRowContext(ctx, `
		SELECT u.email, u.status, s.revoked_at
		FROM ops_sessions s
		JOIN ops_users u ON u.ops_user_id = s.ops_user_id
		WHERE s.session_id = $1 AND s.token_hash = $2`, sessionID, hash).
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
		_, _ = st.revokeUser(ctx, opsUserID)
		return nil, nil
	}
	return &Session{Email: email, Status: status}, nil
}

// renew applies sliding renewal: idle expiry slides to min(now+IdleTTL,
// absolute), persisted to PG and refreshed in the Redis snapshot.
func (st *sessionStore) renew(ctx context.Context, hash string, cached *sessionRedisValue, s *Session, now time.Time) (*Session, error) {
	newIdle := now.Add(st.cfgIdleTTL())
	if newIdle.After(s.AbsoluteExpiresAt) {
		newIdle = s.AbsoluteExpiresAt
	}
	if newIdle.After(s.IdleExpiresAt) {
		if _, err := st.db.ExecContext(ctx, `UPDATE ops_sessions SET last_seen_at = $1, idle_expires_at = $2 WHERE session_id = $3`, now, newIdle, s.SessionID); err != nil {
			return nil, fmt.Errorf("ops session: renew: %w", err)
		}
		s.IdleExpiresAt = newIdle
		cached.IdleExpiresAt = newIdle
	}
	cached.LastSeenAt = now
	ttl := s.AbsoluteExpiresAt.Sub(now)
	if ttl < time.Second {
		ttl = time.Second
	}
	st.cache(ctx, hash, *cached, ttl)
	return s, nil
}

func (st *sessionStore) cfgIdleTTL() time.Duration {
	if st.idleTTL <= 0 {
		return 30 * time.Minute
	}
	return st.idleTTL
}

// lookupRedis returns (value, true) when Redis answered; (nil, true) for a
// negative cache hit; (nil, false) when Redis is unavailable (fall back to PG).
func (st *sessionStore) lookupRedis(ctx context.Context, hash string) (*sessionRedisValue, bool) {
	if st.rds == nil {
		return nil, false
	}
	raw, err := st.rds.GetCtx(ctx, sessionKey(hash))
	if err != nil {
		return nil, false
	}
	if raw == "" || raw == "null" {
		if raw == "null" {
			return nil, true
		}
		// Missing: could be evicted/expired; PG is authoritative.
		return nil, false
	}
	var v sessionRedisValue
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return nil, false
	}
	return &v, true
}

func (st *sessionStore) setNegativeCache(ctx context.Context, hash string) {
	if st.rds == nil {
		return
	}
	_ = st.rds.SetexCtx(ctx, sessionKey(hash), "null", 5)
}
