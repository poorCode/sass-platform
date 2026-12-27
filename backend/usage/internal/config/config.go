// Package config defines the usage service configuration: the G4 metering
// consumer and the scheduled rebuild/reconciliation/retention/probe tasks
// (docs/implementation-plan.md IMP-12, docs/architecture/data-plane-gateway.md
// §6, docs/operations/deployment.md §2.1).
package config

import (
	"time"

	"github.com/zeromicro/go-zero/core/stores/redis"
	"github.com/zeromicro/go-zero/rest"
)

// Config is the usage service configuration.
type Config struct {
	rest.RestConf

	// DatabaseURL is the PostgreSQL DSN (etc uses ${DATABASE_URL}).
	DatabaseURL string `json:",optional"`

	// Redis is the shared Redis: the metering stream consumer group and the
	// monthly quota counters reconciled daily.
	Redis redis.RedisConf

	// Consumer configures the metering Redis Stream consumer.
	Consumer ConsumerConf

	// Jobs configures the daily scheduled tasks.
	Jobs JobsConf
}

// ConsumerConf configures the metering stream consumer group
// (data-plane-gateway §6).
type ConsumerConf struct {
	// Stream is the Redis Stream name (default metering:events).
	Stream string `json:",default=metering:events"`
	// DeadLetter is the dead-letter stream name (default metering:dead).
	DeadLetter string `json:",default=metering:dead"`
	// Group is the consumer group name (default usage).
	Group string `json:",default=usage"`
	// ConsumerName identifies this replica (default usage-1).
	ConsumerName string `json:",default=usage-1"`
	// BatchSize is the XREADGROUP/XAUTOCLAIM batch count (default 100).
	BatchSize int64 `json:",default=100"`
	// MaxRetries is the delivery count after which a message is dead-lettered
	// (default 5).
	MaxRetries int `json:",default=5"`
	// ClaimMinIdle is the pending idle time before XAUTOCLAIM reclaims
	// (default 60s).
	ClaimMinIdle time.Duration `json:",default=60s"`
	// ClaimInterval is how often XAUTOCLAIM runs (default 30s).
	ClaimInterval time.Duration `json:",default=30s"`
	// Block is the XREADGROUP blocking wait (default 5s).
	Block time.Duration `json:",default=5s"`
}

// JobsConf configures the daily scheduled tasks.
type JobsConf struct {
	// Interval is how often the daily job runs (default 24h).
	Interval time.Duration `json:",default=24h"`
	// LookbackDays is how many past days the rebuild recomputes (default 7).
	LookbackDays int `json:",default=7"`
	// ProbeEndpoints are the Router endpoints for the daily catalog probe
	// (empty disables the probe).
	ProbeEndpoints []string `json:",optional"`
	// ProbeToken / ProbeTokenHeader are the internal Router credentials.
	ProbeToken       string `json:",optional"`
	ProbeTokenHeader string `json:",default=X-Platform-Service-Token"`
	// ProbeTimeout bounds each probe HTTP request (default 10s).
	ProbeTimeout time.Duration `json:",default=10s"`
	// ReconcileProjectIDs restricts monthly-quota reconciliation to these
	// projects (empty = every project; tests use it to isolate the shared
	// Redis counters).
	ReconcileProjectIDs []string `json:",optional"`
	// ReconcilePersonal restricts personal-quota reconciliation to these
	// "org_id:user_id" members (empty = every member; tests use it to isolate
	// the shared Redis counters).
	ReconcilePersonal []string `json:",optional"`
}
