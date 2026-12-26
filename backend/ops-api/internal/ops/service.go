// Package ops holds the business logic of the internal ops API
// (docs/architecture/ops-console.md §4, ADR-0020): model catalog and price
// versions, organization provisioning and lifecycle, project quotas and tenant
// user operations. The tenant ops API intentionally spans Organizations
// (ADR-0001 limited exception, ADR-0020): every endpoint scopes explicitly and
// every write runs in one transaction together with its ops_audit_events row;
// tenant-affecting operations dual-write audit_events with
// actor=ops_admin:<opu_id> (ops-console §4.6, audit-and-privacy §1).
package ops

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/audit"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/pagination"
	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
	"github.com/zeromicro/go-zero/core/logx"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// Config is the ops service configuration.
type Config struct {
	// ConsoleBaseURL builds one-time invite/reset links:
	// <ConsoleBaseURL>/invite/<token> and /reset/<token>.
	ConsoleBaseURL string
	// RetireNoticeDays is the minimum days a model must stay deprecated
	// before it may be retired (default 30, model-catalog §5).
	RetireNoticeDays int
	// InviteTTL is the first-Owner invitation lifetime (7 days; console-identity §2).
	InviteTTL time.Duration
	// ResetTTL is the password reset token lifetime (1 hour; ops-console §4.4).
	ResetTTL time.Duration
}

// Quota defaults come from the single source of truth internal/ratelimit
// (ratelimit.DefaultQuota): a project without a quotas row inherits them.
// Re-exported here for the ops tests and callers of the ops package.
var (
	DefaultRPM               = ratelimit.DefaultQuota().RPM
	DefaultTPM               = ratelimit.DefaultQuota().TPM
	DefaultConcurrency       = ratelimit.DefaultQuota().Concurrency
	DefaultMonthlyTokenQuota = ratelimit.DefaultQuota().MonthlyTokenQuota
)

// CatalogVersionKey is the Redis version counter the gateway polls to reload
// its catalog/quota snapshot (ADR-0012); shared with internal/ratelimit.
const CatalogVersionKey = ratelimit.CatalogVersionKey

// Service implements the ops API business logic.
type Service struct {
	db    *sql.DB
	rds   *redis.Redis
	clk   clock.Clock
	cfg   Config
	audit *audit.Writer
}

// NewService creates the ops Service, applying config defaults.
func NewService(db *sql.DB, rds *redis.Redis, clk clock.Clock, cfg Config) *Service {
	if clk == nil {
		clk = clock.System{}
	}
	if cfg.RetireNoticeDays <= 0 {
		cfg.RetireNoticeDays = 30
	}
	if cfg.InviteTTL <= 0 {
		cfg.InviteTTL = 7 * 24 * time.Hour
	}
	if cfg.ResetTTL <= 0 {
		cfg.ResetTTL = time.Hour
	}
	return &Service{db: db, rds: rds, clk: clk, cfg: cfg, audit: audit.NewWriterWithNow(db, clk.Now)}
}

// Config returns the effective configuration.
func (s *Service) Config() Config { return s.cfg }

// Actor is the ops admin performing a request (opu_ + ULID).
type Actor struct {
	OpsUserID string
	IP        string
	UserAgent string
}

// opsActor returns the ops_audit_events actor (the raw opu_ id).
func (a Actor) opsActor() string { return a.OpsUserID }

// dualActor returns the audit_events actor form ops_admin:<opu_id>.
func (a Actor) dualActor() string { return "ops_admin:" + a.OpsUserID }

// bumpCatalogVersion increments the gateway snapshot version key after a
// catalog, price or quota write commits (ADR-0012, ops-console §4.5) via the
// shared ratelimit.BumpCatalogVersion. The DB write is already
// committed; a Redis failure is logged (the gateway's 30s poll is the safety
// net) and never turns the committed write into an error.
func (s *Service) bumpCatalogVersion(ctx context.Context) {
	if s.rds == nil {
		return
	}
	if _, err := ratelimit.BumpCatalogVersion(ctx, s.rds); err != nil {
		logx.WithContext(ctx).Errorf("ops: %v", err)
	}
}

// ---------------------------------------------------------------------------
// Cursor pagination helpers (created_at DESC, id DESC order)
// ---------------------------------------------------------------------------

// cursorKey builds the raw (unencoded) cursor value for a (timestamp, id)
// sort key; pagination.PageFrom wraps it in the opaque base64url cursor.
func cursorKey(ts time.Time, id string) string {
	return strconv.FormatInt(ts.UTC().UnixNano(), 10) + "|" + id
}

// decodeIDCursor decodes a cursor produced by pagination.PageFrom(cursorKey). An empty cursor
// means "first page" (ok=false, err=nil); malformed values are 400
// validation_failed with param cursor.
func decodeIDCursor(cursor string) (time.Time, string, bool, error) {
	if cursor == "" {
		return time.Time{}, "", false, nil
	}
	raw, err := pagination.DecodeCursor(cursor)
	if err != nil {
		return time.Time{}, "", false, apperror.ValidationFailed("cursor", pagination.ErrInvalidCursor.Error())
	}
	tsRaw, id, ok := strings.Cut(raw, "|")
	if !ok || tsRaw == "" || id == "" {
		return time.Time{}, "", false, apperror.ValidationFailed("cursor", pagination.ErrInvalidCursor.Error())
	}
	nanos, err := strconv.ParseInt(tsRaw, 10, 64)
	if err != nil {
		return time.Time{}, "", false, apperror.ValidationFailed("cursor", pagination.ErrInvalidCursor.Error())
	}
	return time.Unix(0, nanos).UTC(), id, true, nil
}

// pageLimit validates the raw limit int from a query struct: 0 means default
// (50), values above MaxLimit (100) are rejected as 400 validation_failed.
func pageLimit(limit int) (int, error) {
	if limit > pagination.MaxLimit {
		return 0, apperror.ValidationFailed("limit", pagination.ErrInvalidLimit.Error())
	}
	return pagination.ClampLimit(limit), nil
}

// isUniqueViolation reports whether err is a PostgreSQL unique_violation
// (SQLSTATE 23505), optionally on a specific constraint/index name.
func isUniqueViolation(err error, constraint string) bool {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return false
	}
	if pgErr.Code != "23505" {
		return false
	}
	if constraint != "" && pgErr.ConstraintName != constraint {
		return false
	}
	return true
}

// isExclusionViolation reports whether err is a PostgreSQL exclusion_violation
// (SQLSTATE 23P01).
func isExclusionViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23P01"
}

// formatTime renders a timestamp as RFC 3339 UTC (e.g. 2026-01-01T00:00:00Z).
func formatTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// formatTimePtr renders an optional timestamp as RFC 3339 UTC or nil.
func formatTimePtr(t *time.Time) *string {
	if t == nil {
		return nil
	}
	v := formatTime(*t)
	return &v
}
