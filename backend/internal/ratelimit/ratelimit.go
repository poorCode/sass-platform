// Package ratelimit implements the data-plane quota and rate-limit decision
// engine (docs/data/quota-and-rate-limit.md, ADR-0007, ADR-0008): concurrency
// leases, RPM sliding window, TPM reserve-then-reconcile and monthly token
// quota, all decided and deducted atomically in a single Redis Lua script
// using the Redis server clock (TIME).
//
// It is used by the gateway (IMP-10/11) on the request hot path and by the
// usage service (IMP-12) for the daily monthly-quota reconciliation. The
// package does not depend on gin/go-zero REST layers.
package ratelimit

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/estimator"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// Quota is the per-project effective quota (docs/data/quota-and-rate-limit.md
// §1). A project without a quotas row inherits the platform default.
type Quota struct {
	RPM               int
	TPM               int64
	Concurrency       int
	MonthlyTokenQuota int64
}

// DefaultQuota returns the platform default quota: RPM 600, TPM 200,000,
// concurrency 50, monthly token quota 10,000,000.
func DefaultQuota() Quota {
	return Quota{RPM: 600, TPM: 200000, Concurrency: 50, MonthlyTokenQuota: 10000000}
}

// Config is the limiter configuration. Zero fields take the documented
// defaults (docs/data/quota-and-rate-limit.md §1, §3).
type Config struct {
	// DefaultQuota is the platform default quota for projects without a
	// quotas row. Zero fields inherit DefaultQuota().
	DefaultQuota Quota
	// Window is the RPM/TPM sliding window (default 60s).
	Window time.Duration
	// SliceDuration is the TPM slice width (default 1s; 60 slices per 60s
	// window).
	SliceDuration time.Duration
	// LeaseTTL is the concurrency lease TTL (default 120s).
	LeaseTTL time.Duration
	// HeartbeatInterval is how often in-flight requests renew their lease
	// (default 30s).
	HeartbeatInterval time.Duration
	// SliceTTL is the TTL of each TPM slice and of rl:tpm:total (default
	// 120s).
	SliceTTL time.Duration
	// QuotaCacheTTL is how long the effective quota read from PG is cached
	// in Redis before re-reading (default 10s; PATCH /ops/api/projects/:id/quota
	// also invalidates the cache explicitly and bumps catalog:version).
	QuotaCacheTTL time.Duration
	// DefaultPersonalQuotaMicro is the platform default monthly personal
	// quota in micro-pt for members without a personal_quotas row, used when
	// no PersonalQuotaSource is configured or the source returns a negative
	// value (ADR-0023; default 200 pt = 200_000_000). An explicit 0 from the
	// source is preserved (forbids calls).
	DefaultPersonalQuotaMicro int64
}

func defaultConfig(c Config) Config {
	def := DefaultQuota()
	if c.DefaultQuota.RPM <= 0 {
		c.DefaultQuota.RPM = def.RPM
	}
	if c.DefaultQuota.TPM <= 0 {
		c.DefaultQuota.TPM = def.TPM
	}
	if c.DefaultQuota.Concurrency <= 0 {
		c.DefaultQuota.Concurrency = def.Concurrency
	}
	if c.DefaultQuota.MonthlyTokenQuota <= 0 {
		c.DefaultQuota.MonthlyTokenQuota = def.MonthlyTokenQuota
	}
	if c.Window <= 0 {
		c.Window = 60 * time.Second
	}
	if c.SliceDuration <= 0 {
		c.SliceDuration = time.Second
	}
	if c.SliceDuration > c.Window {
		c.SliceDuration = c.Window
	}
	if c.LeaseTTL <= 0 {
		c.LeaseTTL = 120 * time.Second
	}
	if c.HeartbeatInterval <= 0 {
		c.HeartbeatInterval = 30 * time.Second
	}
	if c.HeartbeatInterval >= c.LeaseTTL {
		c.HeartbeatInterval = c.LeaseTTL / 2
	}
	if c.SliceTTL <= 0 {
		c.SliceTTL = 120 * time.Second
	}
	if c.QuotaCacheTTL <= 0 {
		c.QuotaCacheTTL = 10 * time.Second
	}
	if c.DefaultPersonalQuotaMicro <= 0 {
		c.DefaultPersonalQuotaMicro = DefaultPersonalQuotaMicro
	}
	return c
}

// QuotaSource resolves the effective quota for a project. PGQuotaSource is the
// production PostgreSQL-backed implementation; callers that hold an in-memory
// snapshot (gateway) can supply their own.
type QuotaSource interface {
	Quota(ctx context.Context, projectID string) (Quota, error)
}

// QuotaSourceFunc adapts a function to QuotaSource.
type QuotaSourceFunc func(ctx context.Context, projectID string) (Quota, error)

// Quota implements QuotaSource.
func (f QuotaSourceFunc) Quota(ctx context.Context, projectID string) (Quota, error) {
	return f(ctx, projectID)
}

// Stats holds cumulative in-process counters for a Limiter (exposed for
// metrics and tests; IMP-17 maps them to Prometheus).
type Stats struct {
	// FailOpen counts decisions allowed because the limiter Redis failed
	// (fail-open, ADR-0007).
	FailOpen uint64
	// Rejected counts rejected acquisitions.
	Rejected uint64
}

// Limiter is the quota/rate-limit engine. Create it with New and reuse it
// across requests; it is safe for concurrent use.
type Limiter struct {
	rds      *redis.Redis
	quotas   QuotaSource
	personal PersonalQuotaSource
	cfg      Config
	obs      Observer

	failOpenCount atomic.Uint64
	rejectedCount atomic.Uint64
}

// Option customises a Limiter at construction time.
type Option func(*Limiter)

// WithObserver installs an Observer for metrics/alerting hooks. nil is ignored.
func WithObserver(o Observer) Option {
	return func(l *Limiter) {
		if o != nil {
			l.obs = o
		}
	}
}

// WithPersonalQuotaSource installs the Personal Quota resolver (typically
// PGPersonalQuotaSource). nil is ignored (the limiter then uses
// Config.DefaultPersonalQuotaMicro).
func WithPersonalQuotaSource(s PersonalQuotaSource) Option {
	return func(l *Limiter) {
		if s != nil {
			l.personal = s
		}
	}
}

// New returns a Limiter backed by the given Redis store and quota source.
// rds and quotas may be nil: a nil quotas source uses Config.DefaultQuota, and
// a nil store makes every acquisition fail open (no limiter state available).
func New(rds *redis.Redis, quotas QuotaSource, cfg Config, opts ...Option) *Limiter {
	l := &Limiter{
		rds:    rds,
		quotas: quotas,
		cfg:    defaultConfig(cfg),
		obs:    NoopObserver{},
	}
	for _, opt := range opts {
		opt(l)
	}
	return l
}

// Config returns the effective configuration (defaults applied).
func (l *Limiter) Config() Config { return l.cfg }

// Stats returns the cumulative in-process counters.
func (l *Limiter) Stats() Stats {
	return Stats{FailOpen: l.failOpenCount.Load(), Rejected: l.rejectedCount.Load()}
}

// ReserveTokens implements the reservation formula
// (docs/data/quota-and-rate-limit.md §3):
//
//	reserved = inputEstimate + min(maxCompletionTokens, modelDefaultOutputLimit)
//
// where the input estimate uses the local tokenizer estimator (IMP-03) and
// maxCompletionTokens <= 0 (unspecified) uses the model default output limit.
func ReserveTokens(est *estimator.Estimator, model string, input []byte, maxCompletionTokens, modelDefaultOutputLimit int) int {
	in := 0
	if est != nil {
		in = est.EstimateInput(model, input).Tokens
	}
	return estimator.Reserve(in, maxCompletionTokens, modelDefaultOutputLimit)
}
