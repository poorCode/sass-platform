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

	// Redis is the ops session / rate-limit / catalog-version Redis
	// (ops_session:<hash>, login failure counters, catalog:version).
	Redis redis.RedisConf

	// Auth configures the ops session and CSRF behaviour
	// (docs/architecture/ops-console.md §3.3, ADR-0020).
	Auth AuthConf

	// ConsoleBaseURL is the tenant console origin used to build one-time
	// invite and password-reset links (https://<console-domain>/invite/<token>,
	// /reset/<token>).
	ConsoleBaseURL string `json:",default=http://localhost:3000,optional"`

	// RetireNoticeDays is the minimum number of days a model must stay
	// deprecated before it may be retired (model-catalog §5; default 30).
	RetireNoticeDays int `json:",default=30,optional"`
}

// AuthConf is the ops auth configuration (separate from the tenant console).
type AuthConf struct {
	// SiteOrigin is the configured browser origin for the CSRF Origin/Referer
	// check (scheme://host[:port]).
	SiteOrigin string `json:",default=http://localhost:3000,optional"`
	// SessionSecret is the HMAC key for the session-bound ops CSRF token
	// (OPS_SESSION_SECRET; must differ from the console secret).
	SessionSecret string `json:",default=dev-ops-session-secret-change-me,optional"`
	// CookieSecure sets the Secure attribute on the ops session cookie.
	CookieSecure bool `json:",default=true"`
	// IdleTTL is the sliding idle timeout (default 30m; stricter than console).
	IdleTTL time.Duration `json:",default=30m,optional"`
	// AbsoluteTTL is the absolute session lifetime (default 8h).
	AbsoluteTTL time.Duration `json:",default=8h,optional"`
	// LoginMaxFailures is the max failed logins per (email, IP) window before
	// 429 too_many_attempts (default 10).
	LoginMaxFailures int `json:",default=10,optional"`
	// LoginWindow is the failure-counting window (default 15m).
	LoginWindow time.Duration `json:",default=15m,optional"`
}
