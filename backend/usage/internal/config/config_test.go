package config_test

import (
	"path/filepath"
	"testing"

	"github.com/poorCode/sass-platform/backend/usage/internal/config"
	"github.com/zeromicro/go-zero/core/conf"
)

// The shipped etc/usage.yaml loads with conf.UseEnv, expanding env
// placeholders and applying documented defaults.
func TestLoadUsageYAML(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://u:p@127.0.0.1:5432/db?sslmode=disable")
	t.Setenv("REDIS_ADDR", "127.0.0.1:16379")
	t.Setenv("ROUTER_ENDPOINTS", `["http://router-1:9000"]`)
	t.Setenv("X_PLATFORM_SERVICE_TOKEN", "svc-secret")

	var c config.Config
	path := filepath.Join("..", "..", "etc", "usage.yaml")
	if err := conf.Load(path, &c, conf.UseEnv()); err != nil {
		t.Fatalf("Load %s: %v", path, err)
	}
	if c.Name != "usage" || c.Port != 8083 {
		t.Fatalf("name/port = %q/%d", c.Name, c.Port)
	}
	if c.DatabaseURL != "postgres://u:p@127.0.0.1:5432/db?sslmode=disable" {
		t.Fatalf("DatabaseURL = %q", c.DatabaseURL)
	}
	if c.Redis.Host != "127.0.0.1:16379" || c.Redis.Type != "node" {
		t.Fatalf("Redis = %+v", c.Redis)
	}
	if c.Consumer.Stream != "metering:events" || c.Consumer.DeadLetter != "metering:dead" ||
		c.Consumer.Group != "usage" || c.Consumer.BatchSize != 100 || c.Consumer.MaxRetries != 5 ||
		c.Consumer.ClaimMinIdle.String() != "1m0s" || c.Consumer.ClaimInterval.String() != "30s" ||
		c.Consumer.Block.String() != "5s" {
		t.Fatalf("Consumer = %+v", c.Consumer)
	}
	if c.Jobs.Interval.String() != "24h0m0s" || c.Jobs.LookbackDays != 7 ||
		len(c.Jobs.ProbeEndpoints) != 1 || c.Jobs.ProbeEndpoints[0] != "http://router-1:9000" ||
		c.Jobs.ProbeToken != "svc-secret" || c.Jobs.ProbeTokenHeader != "X-Platform-Service-Token" ||
		c.Jobs.ProbeTimeout.String() != "10s" {
		t.Fatalf("Jobs = %+v", c.Jobs)
	}
	// Explicit zeros are filled from yaml, not go-zero defaults when omitted:
	// port 8083 and DevServer metrics enabled.
	if c.DevServer.Port != 6060 || !c.DevServer.EnableMetrics || c.DevServer.EnablePprof {
		t.Fatalf("DevServer = %+v", c.DevServer)
	}
}
