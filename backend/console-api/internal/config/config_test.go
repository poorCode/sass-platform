package config_test

import (
	"os"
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
	// Platform default personal quota: 200 pt = 200_000_000 micro-pt (ADR-0023).
	if c.PersonalQuota.DefaultMonthlyPTMicro != 200_000_000 {
		t.Fatalf("PersonalQuota.DefaultMonthlyPTMicro = %d, want 200000000", c.PersonalQuota.DefaultMonthlyPTMicro)
	}
}

// A config file that omits the PersonalQuota section loads with the 200 pt
// code default (the field is optional).
func TestLoadConsoleAPIYAML_PersonalQuotaOmittedFallsBackTo200PT(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "minimal.yaml")
	content := "Name: console-api\nHost: 127.0.0.1\nPort: 8081\nRedis:\n  Host: 127.0.0.1:6379\n  Type: node\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	var c config.Config
	if err := conf.Load(path, &c); err != nil {
		t.Fatalf("Load minimal: %v", err)
	}
	if c.PersonalQuota.DefaultMonthlyPTMicro != 0 {
		t.Fatalf("omitted section parsed as %d, want zero (applied default via EffectivePersonalQuotaMicro)", c.PersonalQuota.DefaultMonthlyPTMicro)
	}
	if got := config.EffectivePersonalQuotaMicro(c.PersonalQuota); got != 200_000_000 {
		t.Fatalf("effective default with omitted section = %d, want 200000000", got)
	}
}

// The code default for the platform default personal quota is 200 pt when
// the config omits it (zero or negative falls back to 200_000_000 micro-pt).
func TestEffectivePersonalQuotaMicro_DefaultsTo200PT(t *testing.T) {
	for _, cfg := range []config.PersonalQuotaConf{{}, {DefaultMonthlyPTMicro: 0}, {DefaultMonthlyPTMicro: -5}} {
		if got := config.EffectivePersonalQuotaMicro(cfg); got != 200_000_000 {
			t.Errorf("EffectivePersonalQuotaMicro(%+v) = %d, want 200000000", cfg, got)
		}
	}
	// An explicit positive configuration is honoured (including 0 pt only via
	// the DB row — a zero config is indistinguishable from unset).
	if got := config.EffectivePersonalQuotaMicro(config.PersonalQuotaConf{DefaultMonthlyPTMicro: 500_000_000}); got != 500_000_000 {
		t.Errorf("effective = %d, want 500000000", got)
	}
}
