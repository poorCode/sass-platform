// Package config defines the gateway service configuration
// (docs/architecture/data-plane-gateway.md §3, §7; deployment §3.2).
// Service configuration is loaded once at startup with conf.MustLoad; model
// catalog and quota snapshots refresh at runtime from PG/Redis (ADR-0012).
package config

import (
	"time"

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
