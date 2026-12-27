// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package config

import (
	"time"

	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
	"github.com/zeromicro/go-zero/core/stores/redis"
	"github.com/zeromicro/go-zero/rest"
)

type Config struct {
	rest.RestConf

	// DatabaseURL is the PostgreSQL DSN (etc uses ${DATABASE_URL}).
	DatabaseURL string `json:",optional"`

	// Redis is the console session / rate-limit Redis (session:<hash> keys).
	Redis redis.RedisConf

	// Auth configures the console session and CSRF behaviour
	// (docs/architecture/console-identity.md §3-§5).
	Auth AuthConf

	// PersonalQuota configures the platform default personal quota
	// (ADR-0023, docs/data/quota-and-rate-limit.md §1); optional — omitted
	// sections fall back to 200 pt (DefaultMonthlyPTMicroDefault).
	PersonalQuota PersonalQuotaConf `json:",optional"`
}

// DefaultMonthlyPTMicroDefault is the platform default personal quota: 200 pt
// (= 200_000_000 micro-pt; 1 pt = 1_000_000 micro-pt). A member without a
// personal_quotas row inherits this value; an explicit 0 row forbids calls.
const DefaultMonthlyPTMicroDefault = ratelimit.DefaultPersonalQuotaMicro

// PersonalQuotaConf configures the platform default personal quota
// (gateway and console-api each carry their own copy, both defaulting to
// 200 pt when omitted).
type PersonalQuotaConf struct {
	// DefaultMonthlyPTMicro is the default monthly personal quota in
	// micro-pt; defaults to 200 pt (200_000_000) when omitted.
	DefaultMonthlyPTMicro int64 `json:",default=200000000"`
}

// EffectivePersonalQuotaMicro returns the configured default personal quota
// in micro-pt, falling back to 200 pt when the config is omitted or
// non-positive.
func EffectivePersonalQuotaMicro(cfg PersonalQuotaConf) int64 {
	if cfg.DefaultMonthlyPTMicro <= 0 {
		return DefaultMonthlyPTMicroDefault
	}
	return cfg.DefaultMonthlyPTMicro
}

// AuthConf is the console auth configuration.
type AuthConf struct {
	// SiteOrigin is the configured browser origin for the CSRF Origin/Referer
	// check (scheme://host[:port]).
	SiteOrigin string `json:",default=http://localhost:3000"`
	// SessionSecret is the HMAC key for the session-bound CSRF token
	// (deployment.md §3.2 SESSION_SECRET).
	SessionSecret string `json:",default=dev-session-secret-change-me"`
	// CookieSecure sets the Secure attribute on the session cookie.
	CookieSecure bool `json:",default=true"`
	// IdleTTL is the sliding idle timeout (default 2h).
	IdleTTL time.Duration `json:",default=2h"`
	// AbsoluteTTL is the absolute session lifetime (default 12h).
	AbsoluteTTL time.Duration `json:",default=12h"`
	// LoginMaxFailures is the max failed logins per (email, IP) window
	// before 429 too_many_attempts (default 10).
	LoginMaxFailures int `json:",default=10"`
	// LoginWindow is the failure-counting window (default 15m).
	LoginWindow time.Duration `json:",default=15m"`
	// ResetPasswordMaxPerIP bounds unauthenticated reset-password attempts
	// per IP per LoginWindow (default 10).
	ResetPasswordMaxPerIP int `json:",default=10"`
}
