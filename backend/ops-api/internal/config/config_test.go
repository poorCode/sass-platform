package config_test

import (
	"path/filepath"
	"testing"

	"github.com/poorCode/sass-platform/backend/ops-api/internal/config"
	"github.com/zeromicro/go-zero/core/conf"
)

// The shipped etc/ops-api.yaml pins DevServer 6060 / metrics on / pprof off
// (deployment.md §4) and JSON logs.
func TestLoadOpsAPIYAML_ObservabilityConfig(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://u:p@127.0.0.1:5432/db?sslmode=disable")
	t.Setenv("REDIS_ADDR", "127.0.0.1:6379")
	t.Setenv("SITE_ORIGIN", "http://localhost:3000")
	t.Setenv("OPS_SESSION_SECRET", "s")
	t.Setenv("CONSOLE_BASE_URL", "http://localhost:3000")
	t.Setenv("RETIRE_NOTICE_DAYS", "30")

	var c config.Config
	path := filepath.Join("..", "..", "etc", "ops-api.yaml")
	if err := conf.Load(path, &c, conf.UseEnv()); err != nil {
		t.Fatalf("Load %s: %v", path, err)
	}
	if c.Port != 8082 || c.Name != "ops-api" {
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
		t.Fatal("ops-api Verbose must stay off")
	}
}
