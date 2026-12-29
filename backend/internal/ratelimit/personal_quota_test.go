package ratelimit_test

import (
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/apikey"
)

// Personal Quota config-cache key format shared by console-api (write path
// invalidation via apikey.GatewayCache) and the gateway (read path in
// PGPersonalQuotaSource). The eviction behaviour itself is covered at the
// apikey.GatewayCache interface (internal/apikey/gateway_cache_test.go) and
// through PGPersonalQuotaSource in personal_limit_test.go.
func TestPersonalQuotaCacheKeyFormat(t *testing.T) {
	if got := apikey.PersonalQuotaCacheKey("org_a", "usr_b"); got != "quota:personal:cfg:org_a:usr_b" {
		t.Errorf("PersonalQuotaCacheKey = %q", got)
	}
}
