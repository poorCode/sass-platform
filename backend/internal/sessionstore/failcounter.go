package sessionstore

import (
	"context"
	"strconv"
	"time"

	"github.com/zeromicro/go-zero/core/stores/redis"
)

// FailCounter counts login failures per (email, IP) in Redis with a fixed
// window: the first failure in a window sets the key TTL; reaching maxFailures
// blocks further attempts until the key expires (ADR-0013/ADR-0020 login
// throttling). Redis being unavailable fails open (no counter, no block).
type FailCounter struct {
	rds         *redis.Redis
	keyPrefix   string
	maxFailures int
	window      time.Duration
}

// NewFailCounter returns a FailCounter. keyPrefix namespaces the Redis keys
// ("login:fail:" for the console, "ops_login:fail:" for ops) so the two
// identities never share counters. A non-positive window defaults to 15m.
func NewFailCounter(rds *redis.Redis, keyPrefix string, maxFailures int, window time.Duration) *FailCounter {
	if window <= 0 {
		window = 15 * time.Minute
	}
	return &FailCounter{rds: rds, keyPrefix: keyPrefix, maxFailures: maxFailures, window: window}
}

// Key returns the Redis key for (email, ip).
func (c *FailCounter) Key(email, ip string) string {
	return c.keyPrefix + email + ":" + ip
}

// Blocked returns the remaining Retry-After seconds when the counter has
// reached the limit, or 0.
func (c *FailCounter) Blocked(ctx context.Context, key string) int {
	if c.rds == nil {
		return 0
	}
	val, err := c.rds.GetCtx(ctx, key)
	if err != nil || val == "" {
		return 0
	}
	n, _ := strconv.Atoi(val)
	if n < c.maxFailures {
		return 0
	}
	// Retry-After = remaining TTL (minimum 1s).
	ttl, err := c.rds.TtlCtx(ctx, key)
	if err != nil || ttl < 1 {
		ttl = int(c.window.Seconds())
		if ttl < 1 {
			ttl = 1
		}
	}
	return ttl
}

// RecordFailure increments the counter for key. A fixed window starts at the
// first failure: the TTL is set only when the key has none (resetting it on
// every failure would extend the window).
func (c *FailCounter) RecordFailure(ctx context.Context, key string) {
	if c.rds == nil {
		return
	}
	if _, err := c.rds.IncrCtx(ctx, key); err == nil {
		window := int(c.window.Seconds())
		if window < 1 {
			window = 1
		}
		if ttl, err := c.rds.TtlCtx(ctx, key); err == nil && ttl < 0 {
			_ = c.rds.ExpireCtx(ctx, key, window)
		}
	}
}

// Clear deletes the counter key (a successful login).
func (c *FailCounter) Clear(ctx context.Context, key string) {
	if c.rds == nil {
		return
	}
	_, _ = c.rds.DelCtx(ctx, key)
}
