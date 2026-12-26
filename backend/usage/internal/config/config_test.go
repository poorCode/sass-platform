package config_test

import (
	"path/filepath"
	"testing"

	"github.com/poorCode/sass-platform/backend/usage/internal/config"
	"github.com/zeromicro/go-zero/core/conf"
)

// The shipped etc/usage.yaml pins DevServer 6060 / metrics on / pprof off
// (deployment.md §4), JSON logs, and the internal-only main port.
func TestLoadUsageYAML_ObservabilityConfig(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://u:p@127.0.0.1:5432/db?sslmode=disable")
	t.Setenv("REDIS_ADDR", "127.0.0.1:6379")
	t.Setenv("ROUTER_ENDPOINTS", `["http://router:9000"]`)
	t.Setenv("X_PLATFORM_SERVICE_TOKEN", "svc")

	var c config.Config
	path := filepath.Join("..", "..", "etc", "usage.yaml")
	if err := conf.Load(path, &c, conf.UseEnv()); err != nil {
		t.Fatalf("Load %s: %v", path, err)
	}
	if c.Port != 8083 || c.Name != "usage" {
		t.Fatalf("name/port = %q/%d", c.Name, c.Port)
	}
	if c.DevServer.Port != 6060 || !c.DevServer.EnableMetrics || c.DevServer.EnablePprof {
		t.Fatalf("DevServer = %+v, want 6060/metrics on/pprof off", c.DevServer)
	}
	if c.Log.Encoding != "json" {
		t.Fatalf("Log.Encoding = %q", c.Log.Encoding)
	}
	if !c.Telemetry.Disabled {
		t.Fatal("native go-zero Telemetry must be disabled (internal/otelx owns tracing)")
	}
	if c.Verbose {
		t.Fatal("usage Verbose must stay off")
	}
}
