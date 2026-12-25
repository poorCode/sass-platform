package config_test

import (
	"path/filepath"
	"testing"

	"github.com/poorCode/sass-platform/backend/console-api/internal/config"
	"github.com/zeromicro/go-zero/core/conf"
)

// The shipped etc/console-api.yaml loads with conf.UseEnv and pins the
// observability configuration: DevServer on the internal port 6060 with
// metrics enabled and pprof disabled (deployment.md §4), JSON logs.
func TestLoadConsoleAPIYAML_ObservabilityConfig(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://u:p@127.0.0.1:5432/db?sslmode=disable")
	t.Setenv("REDIS_ADDR", "127.0.0.1:6379")
	t.Setenv("SITE_ORIGIN", "http://localhost:3000")
	t.Setenv("SESSION_SECRET", "s")
	t.Setenv("USAGE_EXPORT_DIR", "/tmp/exports")

	var c config.Config
	path := filepath.Join("..", "..", "etc", "console-api.yaml")
	if err := conf.Load(path, &c, conf.UseEnv()); err != nil {
		t.Fatalf("Load %s: %v", path, err)
	}
	if c.Port != 8081 || c.Name != "console-api" {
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
		t.Fatal("console-api Verbose must stay off")
	}
}
