// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package config

import (
	"time"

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

	// Usage configures the async usage CSV export worker (IMP-08).
	Usage UsageConf
}

// UsageConf is the usage export configuration.
type UsageConf struct {
	// ExportDir is the directory CSV export files are written to
	// (default: $TMPDIR/sass-platform-usage-exports).
	ExportDir string `json:",optional"`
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
