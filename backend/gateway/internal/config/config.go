// Package config defines the gateway service configuration
// (docs/architecture/data-plane-gateway.md §3, §7; deployment §3.2).
// Service configuration is loaded once at startup with conf.MustLoad; model
// catalog and quota snapshots refresh at runtime from PG/Redis (ADR-0012).
package config

import (
	"time"

	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
	"github.com/zeromicro/go-zero/core/stores/redis"
	"github.com/zeromicro/go-zero/rest"
)

// Config is the gateway service configuration.
type Config struct {
	rest.RestConf

	// DatabaseURL is the PostgreSQL DSN (etc uses ${DATABASE_URL}).
	DatabaseURL string `json:",optional"`

	// Redis is the data-plane Redis: API-key auth cache, rate limiter and the
	// metering stream.
	Redis redis.RedisConf

	// Auth configures the API-key authentication cache (T-AUTH-03).
	Auth AuthConf

	// Router configures the upstream OpenAI-compatible Router pool
	// (data-plane-gateway §3).
	Router RouterConf

	// Metering configures the metering event stream (data-plane-gateway §6).
	Metering MeteringConf

	// Catalog configures the in-process model catalog snapshot refresh
	// (data-plane-gateway §7, ADR-0012).
	Catalog CatalogConf

	// DefaultQuota is the platform default quota for projects without a
	// quotas row, held in the gateway's in-process snapshot
	// (docs/data/quota-and-rate-limit.md §1, ADR-0012).
	DefaultQuota QuotaConf `json:",optional"`

	// PersonalQuota configures the platform default Personal Quota for
	// members without a personal_quotas row (ADR-0023,
	// docs/data/quota-and-rate-limit.md §1, §7). Console-api carries its own
	// copy with the same default (200 pt).
	PersonalQuota PersonalQuotaConf `json:",optional"`

	// Graceful configures the graceful-shutdown drain window
	// (data-plane-gateway §8).
	Graceful GracefulConf `json:",optional"`

	// Canary configures the per-Project canary hop (deployment.md §6.2).
	Canary CanaryConf `json:",optional"`
}

// CanaryConf configures the per-Project canary hop
// (docs/operations/deployment.md §6.2): when the stable gateway has
// authenticated a request whose Project is a member of the Redis Set
// Canary.SetKey (canary:projects), it forwards the original request to
// Canary.Endpoints (the gateway-canary Service) with X-Canary-Hop: 1. The
// gateway-canary Deployment runs with Mode=true (and no endpoints) and never
// forwards; a gateway receiving X-Canary-Hop never forwards either.
type CanaryConf struct {
	// Mode marks this deployment as the canary: it never forwards requests.
	Mode bool `json:",default=false"`
	// SetKey is the Redis Set holding the canary project IDs
	// (default canary:projects).
	SetKey string `json:",default=canary:projects"`
	// Endpoints are the gateway-canary Service addresses
	// (e.g. http://gateway-canary.<ns>.svc.cluster.local:8080); empty
	// disables the hop. Non-sensitive, values-<env>.yaml.
	Endpoints []string `json:",optional"`
}

// QuotaConf is the platform default project quota (docs/data/quota-and-rate-limit.md §1).
type QuotaConf struct {
	RPM               int   `json:",default=600"`
	TPM               int64 `json:",default=200000"`
	Concurrency       int   `json:",default=50"`
	MonthlyTokenQuota int64 `json:",default=10000000"`
}

// PersonalQuotaConf configures the platform default monthly personal quota
// in micro-pt (1 pt = 1_000_000 micro-pt). An explicit personal_quotas row
// (including 0, which forbids calls) always wins.
type PersonalQuotaConf struct {
	// DefaultMonthlyPTMicro is the default monthly personal quota in
	// micro-pt; defaults to 200 pt (200_000_000) when omitted.
	DefaultMonthlyPTMicro int64 `json:",default=200000000"`
	// CacheTTL is how long the effective quota read from PG is cached in
	// redis (quota:personal:cfg:<org_id>:<user_id>) before re-reading
	// (default 10s; console-api deletes the key after a quota write).
	CacheTTL time.Duration `json:",default=10s"`
}

// EffectivePersonalQuotaMicro returns the configured default personal quota
// in micro-pt, falling back to 200 pt when the config is omitted or
// non-positive (matches console-api's config.EffectivePersonalQuotaMicro).
func EffectivePersonalQuotaMicro(cfg PersonalQuotaConf) int64 {
	if cfg.DefaultMonthlyPTMicro <= 0 {
		return ratelimit.DefaultPersonalQuotaMicro
	}
	return cfg.DefaultMonthlyPTMicro
}

// GracefulConf configures graceful shutdown (data-plane-gateway §8).
type GracefulConf struct {
	// DrainTimeout is how long in-flight requests may finish after SIGTERM
	// before streaming requests are force-cancelled (default 60s).
	DrainTimeout time.Duration `json:",default=60s"`
}

// AuthConf configures API-key authentication caching.
type AuthConf struct {
	// CacheTTL is the positive cache TTL for apikey:auth:<sha256> (default 60s).
	CacheTTL time.Duration `json:",default=60s"`
	// NegativeTTL is the negative cache TTL for unknown key hashes (default 5s).
	NegativeTTL time.Duration `json:",default=5s"`
}

// RouterConf configures the upstream Router endpoints and timeouts.
type RouterConf struct {
	// Endpoints is the static Router endpoint list (scheme://host:port),
	// load-balanced round-robin.
	Endpoints []string `json:",optional"`
	// ServiceToken is the internal service credential value sent to the Router.
	ServiceToken string `json:",optional"`
	// TokenHeader is the header carrying the internal service credential
	// (default X-Platform-Service-Token).
	TokenHeader string `json:",default=X-Platform-Service-Token"`
	// ConnectTimeout bounds dialing the Router (default 1s).
	ConnectTimeout time.Duration `json:",default=1s"`
	// NonStreamTimeout bounds a non-streaming upstream call (default 300s).
	NonStreamTimeout time.Duration `json:",default=300s"`
	// StreamFirstByteTimeout bounds waiting for the first SSE byte (default 60s;
	// used by IMP-11 streaming).
	StreamFirstByteTimeout time.Duration `json:",default=60s"`
	// StreamIdleTimeout bounds inter-frame idle time on a stream (default 120s).
	StreamIdleTimeout time.Duration `json:",default=120s"`
	// StreamTotalTimeout bounds a whole stream (default 30m).
	StreamTotalTimeout time.Duration `json:",default=30m"`
	// MaxRetries is the number of retries on another Router instance when no
	// response bytes were received yet (default 1; data-plane-gateway §3).
	MaxRetries int `json:",default=1"`
	// MaxIdleConnsPerHost is the upstream connection pool idle size (default 100).
	MaxIdleConnsPerHost int `json:",default=100"`
	// MaxConnsPerHost is the upstream connection pool per-host cap (default 500).
	MaxConnsPerHost int `json:",default=500"`
	// IdleConnTimeout is the upstream idle connection timeout (default 90s).
	IdleConnTimeout time.Duration `json:",default=90s"`
}

// MeteringConf configures the metering event enqueue and fallback chain
// (data-plane-gateway §6, ADR-0011).
type MeteringConf struct {
	// Stream is the Redis Stream name (default metering:events).
	Stream string `json:",default=metering:events"`
	// MaxLen caps the approximate stream length (default 100000).
	MaxLen int64 `json:",default=100000"`
	// SpoolDir is the local disk spool directory used when XADD and the direct
	// PG write both fail (emptyDir in k8s; default /var/lib/sass/spool).
	SpoolDir string `json:",default=/var/lib/sass/spool"`
	// PGRetries is the number of direct PG write attempts after XADD fails
	// (default 2).
	PGRetries int `json:",default=2"`
	// ReplayInterval is how often the spool compensation task replays spooled
	// events into PG (default 30s).
	ReplayInterval time.Duration `json:",default=30s"`
}

// CatalogConf configures the model catalog snapshot refresh (ADR-0012).
type CatalogConf struct {
	// RefreshInterval is the periodic full-snapshot refresh interval
	// (default 30s).
	RefreshInterval time.Duration `json:",default=30s"`
	// VersionPollInterval is how often catalog:version is checked (default 1s).
	VersionPollInterval time.Duration `json:",default=1s"`
}
