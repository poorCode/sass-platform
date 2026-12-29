package sessionstore_test

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/sessionstore"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

type fixture struct {
	db      *sql.DB
	rds     *redis.Redis
	clk     *clock.Fake
	store   *sessionstore.Store
	orgID   string
	userID  string
	email   string
	newStor func(f *fixture) *sessionstore.Store
}

// seed builds a store over the console `sessions` table with an identity
// spec whose live/full hooks read the users and memberships rows. It is the
// smallest identity that exercises the whole shared protocol (no org column
// complexity in the hooks).
func seed(t *testing.T) *fixture {
	t.Helper()
	db, _ := dbtest.TempDB(t)
	rds := dbtest.Redis(t)
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	suffix := strings.ToLower(ids.Real("t_"))
	f := &fixture{
		db:     db,
		rds:    rds,
		clk:    clock.NewFake(now),
		orgID:  "org_" + suffix,
		userID: "usr_" + suffix,
		email:  "user-" + suffix + "@example.com",
	}
	if _, err := db.Exec(`INSERT INTO organizations (id, name, status) VALUES ($1, 'Acme', 'active'), ($2, 'Other', 'active')`, f.orgID, f.orgID+"2"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO users (user_id, email, password_hash, status) VALUES ($1, $2, 'x', 'active')`, f.userID, f.email); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES
		($1, $2, $3, 'owner', 'active'), ($4, $2, $5, 'viewer', 'active')`,
		"mem_"+suffix, f.userID, f.orgID, "mem2_"+suffix, f.orgID+"2"); err != nil {
		t.Fatal(err)
	}
	f.newStor = func(_ *fixture) *sessionstore.Store {
		spec := sessionstore.Spec{
			Table:          "sessions",
			UserColumn:     "user_id",
			HasOrgColumn:   true,
			RedisPrefix:    "session:",
			DefaultIdleTTL: 2 * time.Hour,
			LoadLive:       loadLive,
			LoadFull:       loadFull,
		}
		return sessionstore.New(f.db, f.rds, f.clk, 2*time.Hour, spec, nil)
	}
	f.store = f.newStor(f)
	return f
}

// loadLive reads the user status and the active membership role for the
// session's current org; a missing membership returns nil (invalid).
func loadLive(ctx context.Context, st *sessionstore.Store, _ string, cached *sessionstore.Record) (*sessionstore.Live, error) {
	var email, userStatus string
	var role sql.NullString
	err := st.DB().QueryRowContext(ctx, `
		SELECT u.email, u.status, m.role
		FROM users u
		LEFT JOIN memberships m ON m.user_id = u.user_id AND m.org_id = $2 AND m.status = 'active' AND m.deleted_at IS NULL
		WHERE u.user_id = $1`, cached.UserID, cached.OrgID).Scan(&email, &userStatus, &role)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if userStatus != "active" || !role.Valid {
		return nil, nil
	}
	return &sessionstore.Live{Email: email, UserStatus: userStatus, OrgID: cached.OrgID, Role: role.String}, nil
}

// loadFull reloads the session row and live state on a cache miss.
func loadFull(ctx context.Context, st *sessionstore.Store, hash string) (*sessionstore.Full, error) {
	var (
		f      sessionstore.Full
		rev    sql.NullTime
		role   sql.NullString
		status string
	)
	err := st.DB().QueryRowContext(ctx, `
		SELECT s.session_id, s.user_id, u.email, u.status, s.current_org_id, m.role,
		       s.created_at, s.idle_expires_at, s.absolute_expires_at, s.revoked_at
		FROM sessions s
		JOIN users u ON u.user_id = s.user_id
		LEFT JOIN memberships m ON m.user_id = s.user_id AND m.org_id = s.current_org_id AND m.status = 'active' AND m.deleted_at IS NULL
		WHERE s.token_hash = $1`, hash).
		Scan(&f.SessionID, &f.UserID, &f.Email, &status, &f.OrgID, &role,
			&f.CreatedAt, &f.IdleExpiresAt, &f.AbsoluteExpiresAt, &rev)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	f.UserStatus = status
	f.Role = role.String
	f.Revoked = rev.Valid
	return &f, nil
}

func wantUnauthenticated(t *testing.T, err error) {
	t.Helper()
	var appErr *apperror.Error
	if !errors.As(err, &appErr) || appErr.Status != 401 || appErr.Code != "unauthenticated" {
		t.Fatalf("err = %v, want 401 unauthenticated", err)
	}
}

func TestStore_CreateValidateHotPathAndRenew(t *testing.T) {
	t.Parallel()
	f := seed(t)
	ctx := context.Background()
	tok, err := f.store.Create(ctx, sessionstore.CreateParams{
		UserID: f.userID, OrgID: f.orgID, IP: "10.0.0.1", UserAgent: "ua",
		Now: f.clk.Now(), IdleTTL: 2 * time.Hour, AbsoluteTTL: 12 * time.Hour,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if tok.Token == "" || tok.TokenHash == "" || tok.SessionID == "" || tok.MaxAge != 12*3600 {
		t.Fatalf("token = %+v", tok)
	}
	// Row stored with the token hash (never the plaintext) and the org.
	var hash, orgID string
	if err := f.db.QueryRow(`SELECT token_hash, current_org_id FROM sessions WHERE session_id = $1`, tok.SessionID).Scan(&hash, &orgID); err != nil {
		t.Fatal(err)
	}
	if hash != tok.TokenHash || orgID != f.orgID {
		t.Fatalf("row hash=%q org=%q", hash, orgID)
	}
	// Redis snapshot written.
	if raw, err := f.rds.GetCtx(ctx, f.store.Key(tok.TokenHash)); err != nil || raw == "" {
		t.Fatalf("snapshot missing: %q %v", raw, err)
	}

	// Validate on the hot path returns the live identity state.
	rec, err := f.store.Validate(ctx, tok.TokenHash)
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if rec.UserID != f.userID || rec.Email != f.email || rec.OrgID != f.orgID || rec.Role != "owner" {
		t.Fatalf("record = %+v", rec)
	}

	// 20 minutes later: still valid, idle expiry slides to now+2h.
	f.clk.Advance(20 * time.Minute)
	if _, err := f.store.Validate(ctx, tok.TokenHash); err != nil {
		t.Fatalf("Validate after advance: %v", err)
	}
	var idle time.Time
	if err := f.db.QueryRow(`SELECT idle_expires_at FROM sessions WHERE session_id = $1`, tok.SessionID).Scan(&idle); err != nil {
		t.Fatal(err)
	}
	if want := f.clk.Now().Add(2 * time.Hour); !idle.Equal(want) {
		t.Fatalf("idle_expires_at = %v, want %v", idle, want)
	}

	// Past the absolute TTL: rejected and the cache dropped.
	f.clk.Advance(13 * time.Hour)
	wantUnauthenticated(t, errOrNil(f.store.Validate(ctx, tok.TokenHash)))
}

func errOrNil[T any](_ *T, err error) error { return err }

func TestStore_FallbackOnCacheMissAndRevoke(t *testing.T) {
	t.Parallel()
	f := seed(t)
	ctx := context.Background()
	fallbacks := 0
	spec := sessionstore.Spec{
		Table: "sessions", UserColumn: "user_id", HasOrgColumn: true,
		RedisPrefix: "session:", DefaultIdleTTL: 2 * time.Hour,
		LoadLive: loadLive, LoadFull: loadFull,
	}
	f.store = sessionstore.New(f.db, f.rds, f.clk, 2*time.Hour, spec, func() { fallbacks++ })
	tok, err := f.store.Create(ctx, sessionstore.CreateParams{
		UserID: f.userID, OrgID: f.orgID, Now: f.clk.Now(), IdleTTL: 2 * time.Hour, AbsoluteTTL: 12 * time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Warm cache: no fallback.
	if _, err := f.store.Validate(ctx, tok.TokenHash); err != nil {
		t.Fatal(err)
	}
	if fallbacks != 0 {
		t.Fatalf("fallbacks = %d, want 0", fallbacks)
	}
	// Drop the snapshot: PG fallback fires and refills the cache.
	f.store.DropCache(ctx, tok.TokenHash)
	if _, err := f.store.Validate(ctx, tok.TokenHash); err != nil {
		t.Fatalf("Validate after cache drop: %v", err)
	}
	if fallbacks != 1 {
		t.Fatalf("fallbacks = %d, want 1", fallbacks)
	}

	// Revoke: PG revoked_at and the cache entry are both cleared.
	if err := f.store.Revoke(ctx, tok.TokenHash); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	wantUnauthenticated(t, errOrNil(f.store.Validate(ctx, tok.TokenHash)))

	// Unknown token: negative cache entry and 401.
	wantUnauthenticated(t, errOrNil(f.store.Validate(ctx, "unknown-"+f.userID)))
}

func TestStore_RevokeUserDropsAllSessions(t *testing.T) {
	t.Parallel()
	f := seed(t)
	ctx := context.Background()
	mk := func() *sessionstore.Token {
		tok, err := f.store.Create(ctx, sessionstore.CreateParams{
			UserID: f.userID, OrgID: f.orgID, Now: f.clk.Now(), IdleTTL: 2 * time.Hour, AbsoluteTTL: 12 * time.Hour,
		})
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	t1, t2 := mk(), mk()
	hashes, err := f.store.RevokeUser(ctx, f.userID)
	if err != nil {
		t.Fatalf("RevokeUser: %v", err)
	}
	if len(hashes) < 2 {
		t.Fatalf("revoked hashes = %v, want >= 2", hashes)
	}
	for _, tok := range []*sessionstore.Token{t1, t2} {
		if _, err := f.store.Validate(ctx, tok.TokenHash); err == nil {
			t.Fatal("session valid after RevokeUser")
		}
	}
}

func TestStore_DisabledUserRejectedAndNoRedisWorks(t *testing.T) {
	t.Parallel()
	f := seed(t)
	ctx := context.Background()
	tok, err := f.store.Create(ctx, sessionstore.CreateParams{
		UserID: f.userID, OrgID: f.orgID, Now: f.clk.Now(), IdleTTL: 2 * time.Hour, AbsoluteTTL: 12 * time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(`UPDATE users SET status = 'disabled' WHERE user_id = $1`, f.userID); err != nil {
		t.Fatal(err)
	}
	wantUnauthenticated(t, errOrNil(f.store.Validate(ctx, tok.TokenHash)))
	// Re-enable: the revoked/negative snapshot must not resurrect the session
	// without the cache being cleared by the caller; a fresh store without
	// Redis validates from PG, where the user is active again but the cached
	// negative entry is gone in the no-Redis store.
	if _, err := f.db.Exec(`UPDATE users SET status = 'active' WHERE user_id = $1`, f.userID); err != nil {
		t.Fatal(err)
	}
	spec := sessionstore.Spec{
		Table: "sessions", UserColumn: "user_id", HasOrgColumn: true,
		RedisPrefix: "session:", DefaultIdleTTL: 2 * time.Hour,
		LoadLive: loadLive, LoadFull: loadFull,
	}
	noRedis := sessionstore.New(f.db, nil, f.clk, 2*time.Hour, spec, nil)
	if _, err := noRedis.Validate(ctx, tok.TokenHash); err != nil {
		t.Fatalf("no-Redis Validate after re-enable: %v", err)
	}
}

func TestCookieAndCSRF(t *testing.T) {
	t.Parallel()
	spec := sessionstore.CookieSpec{Name: "__Host-session"}
	tok := &sessionstore.Token{Token: "tok", MaxAge: 43200}
	c := sessionstore.CookieFor(spec, tok, true)
	if c.Name != "__Host-session" || c.Value != "tok" || c.MaxAge != 43200 || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.Path != "/" {
		t.Fatalf("CookieFor = %+v", c)
	}
	clr := sessionstore.ClearCookie(spec, false)
	if clr.Name != "__Host-session" || clr.MaxAge != -1 || clr.Secure || !clr.HttpOnly {
		t.Fatalf("ClearCookie = %+v", clr)
	}
	// DeriveCSRF is a deterministic HMAC of the token hash keyed by the secret.
	if a, b := sessionstore.DeriveCSRF("s", "h"), sessionstore.DeriveCSRF("s", "h"); a != b || a == "" {
		t.Fatalf("DeriveCSRF not deterministic: %q %q", a, b)
	}
	if sessionstore.DeriveCSRF("s", "h") == sessionstore.DeriveCSRF("s", "other") {
		t.Fatal("DeriveCSRF does not depend on the token hash")
	}
}

func TestCookieJarAndRawSessionCookie(t *testing.T) {
	t.Parallel()
	jar := sessionstore.CookieJarFromContext(context.Background())
	jar.Add(&http.Cookie{Name: "x", Value: "y"})
	rec := httptest.NewRecorder()
	jar.Write(rec)
	if rec.Header().Get("Set-Cookie") == "" {
		t.Fatal("jar Write did not write")
	}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec = httptest.NewRecorder()
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sessionstore.CookieJarFromContext(r.Context()).Add(&http.Cookie{Name: "a", Value: "b"})
		sessionstore.WriteCookies(w, r)
	})
	sessionstore.CookieJarMiddleware(next).ServeHTTP(rec, req)
	if rec.Header().Get("Set-Cookie") == "" {
		t.Fatal("middleware jar did not write")
	}
	if got := sessionstore.RawSessionCookieFromContext(context.Background()); got != "" {
		t.Fatalf("RawSessionCookieFromContext(empty) = %q", got)
	}
	ctx := sessionstore.WithRawSessionCookie(context.Background(), "raw")
	if got := sessionstore.RawSessionCookieFromContext(ctx); got != "raw" {
		t.Fatalf("RawSessionCookieFromContext = %q", got)
	}
}

func TestFailCounter_BlockedRecordClear(t *testing.T) {
	t.Parallel()
	rds := dbtest.Redis(t)
	ctx := context.Background()
	suffix := strings.ToLower(ids.Real("fc_"))
	fc := sessionstore.NewFailCounter(rds, "login:fail:test:", 2, time.Minute)
	key := fc.Key("u-"+suffix+"@example.com", "10.0.0.1")
	t.Cleanup(func() { fc.Clear(ctx, key) })
	if got := fc.Blocked(ctx, key); got != 0 {
		t.Fatalf("Blocked before failures = %d, want 0", got)
	}
	fc.RecordFailure(ctx, key)
	if got := fc.Blocked(ctx, key); got != 0 {
		t.Fatalf("Blocked after 1 failure = %d, want 0", got)
	}
	fc.RecordFailure(ctx, key)
	// Reached the limit: Retry-After is the remaining TTL (>= 1s).
	if got := fc.Blocked(ctx, key); got < 1 || got > 60 {
		t.Fatalf("Blocked at limit = %d, want in [1, 60]", got)
	}
	// A nil Redis client fails open: never blocked, record/clear are no-ops.
	nilFC := sessionstore.NewFailCounter(nil, "login:fail:test:", 1, time.Minute)
	nilFC.RecordFailure(ctx, key)
	if got := nilFC.Blocked(ctx, key); got != 0 {
		t.Fatalf("nil redis Blocked = %d, want 0", got)
	}
	fc.Clear(ctx, key)
	if got := fc.Blocked(ctx, key); got != 0 {
		t.Fatalf("Blocked after Clear = %d, want 0", got)
	}
}

// HasOrgColumn=false (ops-shaped spec): Create inserts without current_org_id,
// LoadLive returns org-less state, and SetCurrentOrg is a no-op.
func TestStore_NoOrgColumnIdentity(t *testing.T) {
	t.Parallel()
	f := seed(t)
	ctx := context.Background()
	// Own table without an org column, mirroring ops_sessions.
	if _, err := f.db.Exec(`CREATE TABLE alt_sessions (
		session_id text PRIMARY KEY, token_hash text NOT NULL UNIQUE,
		user_id text NOT NULL, created_at timestamptz NOT NULL DEFAULT now(),
		last_seen_at timestamptz NOT NULL DEFAULT now(),
		idle_expires_at timestamptz NOT NULL, absolute_expires_at timestamptz NOT NULL,
		revoked_at timestamptz, ip text, user_agent text)`); err != nil {
		t.Fatal(err)
	}
	spec := sessionstore.Spec{
		Table: "alt_sessions", UserColumn: "user_id", HasOrgColumn: false,
		RedisPrefix: "alt_session:", DefaultIdleTTL: 30 * time.Minute,
		LoadLive: func(ctx context.Context, st *sessionstore.Store, _ string, cached *sessionstore.Record) (*sessionstore.Live, error) {
			var email, status string
			if err := st.DB().QueryRowContext(ctx, `SELECT email, status FROM users WHERE user_id = $1`, cached.UserID).Scan(&email, &status); err != nil {
				return nil, err
			}
			return &sessionstore.Live{Email: email, UserStatus: status}, nil
		},
		LoadFull: func(ctx context.Context, st *sessionstore.Store, hash string) (*sessionstore.Full, error) {
			var f sessionstore.Full
			var rev sql.NullTime
			var status string
			err := st.DB().QueryRowContext(ctx, `SELECT s.session_id, s.user_id, u.email, u.status, s.created_at, s.idle_expires_at, s.absolute_expires_at, s.revoked_at
				FROM alt_sessions s JOIN users u ON u.user_id = s.user_id WHERE s.token_hash = $1`, hash).
				Scan(&f.SessionID, &f.UserID, &f.Email, &status, &f.CreatedAt, &f.IdleExpiresAt, &f.AbsoluteExpiresAt, &rev)
			if errors.Is(err, sql.ErrNoRows) {
				return nil, nil
			}
			if err != nil {
				return nil, err
			}
			f.UserStatus = status
			f.Revoked = rev.Valid
			return &f, nil
		},
	}
	store := sessionstore.New(f.db, f.rds, f.clk, 30*time.Minute, spec, nil)
	tok, err := store.Create(ctx, sessionstore.CreateParams{
		UserID: f.userID, OrgID: "ignored", Now: f.clk.Now(), IdleTTL: 30 * time.Minute, AbsoluteTTL: 8 * time.Hour,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if tok.MaxAge != 8*3600 {
		t.Fatalf("MaxAge = %d", tok.MaxAge)
	}
	rec, err := store.Validate(ctx, tok.TokenHash)
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if rec.OrgID != "" || rec.Email != f.email || rec.UserStatus != "active" {
		t.Fatalf("record = %+v", rec)
	}
	if err := store.SetCurrentOrg(ctx, tok.SessionID, f.orgID); err != nil {
		t.Fatalf("SetCurrentOrg (no org column) = %v", err)
	}
	// Cache dropped: the full-row reload path works without an org column.
	store.DropCache(ctx, tok.TokenHash)
	if _, err := store.Validate(ctx, tok.TokenHash); err != nil {
		t.Fatalf("Validate after cache drop: %v", err)
	}
}

// DropUserCache removes every cached snapshot of the user's sessions (used
// after change-password / reset-password revokes all sessions in PG).
func TestStore_DropUserCache(t *testing.T) {
	t.Parallel()
	f := seed(t)
	ctx := context.Background()
	t1, err := f.store.Create(ctx, sessionstore.CreateParams{
		UserID: f.userID, OrgID: f.orgID, Now: f.clk.Now(), IdleTTL: 2 * time.Hour, AbsoluteTTL: 12 * time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	t2, err := f.store.Create(ctx, sessionstore.CreateParams{
		UserID: f.userID, OrgID: f.orgID, Now: f.clk.Now(), IdleTTL: 2 * time.Hour, AbsoluteTTL: 12 * time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.store.DropUserCache(ctx, f.userID)
	for _, tok := range []*sessionstore.Token{t1, t2} {
		if exists, err := f.rds.ExistsCtx(ctx, f.store.Key(tok.TokenHash)); err != nil || exists {
			t.Fatalf("snapshot %s still cached after DropUserCache (exists=%v err=%v)", tok.TokenHash, exists, err)
		}
	}
	// A nil Redis client is a no-op.
	spec := sessionstore.Spec{Table: "sessions", UserColumn: "user_id", HasOrgColumn: true, RedisPrefix: "session:", DefaultIdleTTL: time.Hour}
	sessionstore.New(f.db, nil, f.clk, time.Hour, spec, nil).DropUserCache(ctx, f.userID)
	// A closed DB logs and returns without panicking.
	closed, _ := dbtest.TempDB(t)
	_ = closed.Close()
	sessionstore.New(closed, f.rds, f.clk, time.Hour, spec, nil).DropUserCache(ctx, f.userID)
}

// SetCurrentOrg updates the session's current_org_id when the identity has an
// org column, and the next validation reports the new org.
func TestStore_SetCurrentOrg(t *testing.T) {
	t.Parallel()
	f := seed(t)
	ctx := context.Background()
	tok, err := f.store.Create(ctx, sessionstore.CreateParams{
		UserID: f.userID, OrgID: f.orgID, Now: f.clk.Now(), IdleTTL: 2 * time.Hour, AbsoluteTTL: 12 * time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	otherOrg := f.orgID + "2"
	if err := f.store.SetCurrentOrg(ctx, tok.SessionID, otherOrg); err != nil {
		t.Fatalf("SetCurrentOrg: %v", err)
	}
	f.store.DropCache(ctx, tok.TokenHash)
	rec, err := f.store.Validate(ctx, tok.TokenHash)
	if err != nil {
		t.Fatalf("Validate after switch: %v", err)
	}
	if rec.OrgID != otherOrg || rec.Role != "viewer" {
		t.Fatalf("record after switch = org %q role %q, want %q/viewer", rec.OrgID, rec.Role, otherOrg)
	}
}

// New applies the Spec default idle TTL and a nil clock falls back to the
// system clock; Validate/Revoke work on a nil clock store.
func TestStore_NewDefaultsAndNilClock(t *testing.T) {
	t.Parallel()
	f := seed(t)
	spec := sessionstore.Spec{
		Table: "sessions", UserColumn: "user_id", HasOrgColumn: true,
		RedisPrefix: "session:", DefaultIdleTTL: 30 * time.Minute,
		LoadLive: loadLive, LoadFull: loadFull,
	}
	store := sessionstore.New(f.db, f.rds, nil, 0, spec, nil)
	tok, err := store.Create(context.Background(), sessionstore.CreateParams{
		UserID: f.userID, OrgID: f.orgID, Now: time.Now().UTC(), IdleTTL: 30 * time.Minute, AbsoluteTTL: time.Hour,
	})
	if err != nil {
		t.Fatalf("Create with system clock: %v", err)
	}
	if _, err := store.Validate(context.Background(), tok.TokenHash); err != nil {
		t.Fatalf("Validate with system clock: %v", err)
	}
}
