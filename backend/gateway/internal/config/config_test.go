package config_test

import (
	"path/filepath"
	"testing"

	"github.com/poorCode/sass-platform/backend/gateway/internal/config"
	"github.com/zeromicro/go-zero/core/conf"
)

// The shipped etc/gateway.yaml loads with conf.UseEnv, expanding the env
// placeholders and applying the documented defaults for omitted fields.
func TestLoadGatewayYAML(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://u:p@127.0.0.1:5432/db?sslmode=disable")
	t.Setenv("REDIS_ADDR", "127.0.0.1:6379")
	t.Setenv("ROUTER_ENDPOINTS", `["http://router-1:9000","http://router-2:9000"]`)
	t.Setenv("X_PLATFORM_SERVICE_TOKEN", "svc-secret")
	t.Setenv("METERING_SPOOL_DIR", "/tmp/spool-test")
	t.Setenv("CANARY_MODE", "false")
	t.Setenv("CANARY_PROJECTS", "canary:projects")
	t.Setenv("CANARY_GATEWAY_ENDPOINTS", `["http://gateway-canary:8080"]`)

	var c config.Config
	path := filepath.Join("..", "..", "etc", "gateway.yaml")
	if err := conf.Load(path, &c, conf.UseEnv()); err != nil {
		t.Fatalf("Load %s: %v", path, err)
	}
	if c.Name != "gateway" || c.Port != 8080 {
		t.Fatalf("name/port = %q/%d", c.Name, c.Port)
	}
	if c.DatabaseURL != "postgres://u:p@127.0.0.1:5432/db?sslmode=disable" {
		t.Fatalf("DatabaseURL = %q", c.DatabaseURL)
	}
	if c.Redis.Host != "127.0.0.1:6379" || c.Redis.Type != "node" {
		t.Fatalf("Redis = %+v", c.Redis)
	}
	if len(c.Router.Endpoints) != 2 || c.Router.Endpoints[0] != "http://router-1:9000" || c.Router.Endpoints[1] != "http://router-2:9000" {
		t.Fatalf("Endpoints = %v", c.Router.Endpoints)
	}
	if c.Router.ServiceToken != "svc-secret" || c.Router.TokenHeader != "X-Platform-Service-Token" {
		t.Fatalf("Router token config = %+v", c.Router)
	}
	if c.Router.ConnectTimeout.String() != "1s" || c.Router.NonStreamTimeout.String() != "5m0s" ||
		c.Router.StreamFirstByteTimeout.String() != "1m0s" || c.Router.StreamIdleTimeout.String() != "2m0s" ||
		c.Router.StreamTotalTimeout.String() != "30m0s" {
		t.Fatalf("Router timeouts = %+v", c.Router)
	}
	if c.Auth.CacheTTL.String() != "1m0s" || c.Auth.NegativeTTL.String() != "5s" {
		t.Fatalf("Auth = %+v", c.Auth)
	}
	if c.Metering.Stream != "metering:events" || c.Metering.MaxLen != 100000 {
		t.Fatalf("Metering = %+v", c.Metering)
	}
	if c.Metering.SpoolDir != "/tmp/spool-test" || c.Metering.PGRetries != 2 || c.Metering.ReplayInterval.String() != "30s" {
		t.Fatalf("Metering fallback config = %+v", c.Metering)
	}
	if c.Catalog.RefreshInterval.String() != "30s" || c.Catalog.VersionPollInterval.String() != "1s" {
		t.Fatalf("Catalog = %+v", c.Catalog)
	}
	if c.Router.MaxRetries != 1 || c.Router.MaxIdleConnsPerHost != 100 || c.Router.MaxConnsPerHost != 500 || c.Router.IdleConnTimeout.String() != "1m30s" {
		t.Fatalf("Router retry/pool = %+v", c.Router)
	}
	if c.DefaultQuota.RPM != 600 || c.DefaultQuota.TPM != 200000 || c.DefaultQuota.Concurrency != 50 || c.DefaultQuota.MonthlyTokenQuota != 10000000 {
		t.Fatalf("DefaultQuota = %+v", c.DefaultQuota)
	}
	// Platform default Personal Quota: 200 pt = 200_000_000 micro-pt (ADR-0023).
	if c.PersonalQuota.DefaultMonthlyPTMicro != 200_000_000 {
		t.Fatalf("PersonalQuota.DefaultMonthlyPTMicro = %d, want 200000000", c.PersonalQuota.DefaultMonthlyPTMicro)
	}
	if c.PersonalQuota.CacheTTL.String() != "10s" {
		t.Fatalf("PersonalQuota.CacheTTL = %v, want 10s", c.PersonalQuota.CacheTTL)
	}
	if c.Graceful.DrainTimeout.String() != "1m0s" {
		t.Fatalf("Graceful = %+v", c.Graceful)
	}
	if c.Shutdown.WaitTime.String() != "1m10s" {
		t.Fatalf("Shutdown = %+v", c.Shutdown)
	}
	// The gateway disables go-zero native middlewares that conflict with raw
	// body reads and long upstream calls.
	if c.Middlewares.Timeout || c.Middlewares.MaxBytes || c.Middlewares.Breaker || c.Middlewares.Shedding || c.Middlewares.MaxConns {
		t.Fatalf("native middlewares = %+v", c.Middlewares)
	}
	// T-OBS-02/§2: native Log/Trace are replaced by internal/obslog and
	// internal/otelx; Verbose must stay off (it buffers full response bodies);
	// built-in Prometheus HTTP metrics stay enabled.
	if c.Middlewares.Log || c.Middlewares.Trace {
		t.Fatalf("native Log/Trace must be disabled: %+v", c.Middlewares)
	}
	if !c.Middlewares.Prometheus {
		t.Fatalf("native Prometheus middleware should be enabled: %+v", c.Middlewares)
	}
	if c.Verbose {
		t.Fatal("gateway Verbose must be disabled (buffers full response bodies)")
	}
	if c.Log.Encoding != "json" {
		t.Fatalf("Log.Encoding = %q, want json", c.Log.Encoding)
	}
	if !c.Telemetry.Disabled {
		t.Fatal("native go-zero Telemetry must be disabled (internal/otelx owns tracing)")
	}
	// Deployment §4: DevServer is the internal metrics port; pprof is off.
	if c.DevServer.Port != 6060 || !c.DevServer.EnableMetrics || c.DevServer.EnablePprof {
		t.Fatalf("DevServer = %+v, want port 6060 / metrics on / pprof off", c.DevServer)
	}
	// Deployment §6.2: the stable gateway points at gateway-canary; the set
	// name and mode come from env.
	if c.Canary.Mode {
		t.Fatal("Canary.Mode = true, want stable gateway (false)")
	}
	if c.Canary.SetKey != "canary:projects" {
		t.Fatalf("Canary.SetKey = %q, want canary:projects", c.Canary.SetKey)
	}
	if len(c.Canary.Endpoints) != 1 || c.Canary.Endpoints[0] != "http://gateway-canary:8080" {
		t.Fatalf("Canary.Endpoints = %v", c.Canary.Endpoints)
	}
}

// The code default for the gateway's platform default personal quota is 200 pt
// (200_000_000 micro-pt) when the config omits it, matching console-api.
func TestEffectivePersonalQuotaMicro_GatewayDefaultsTo200PT(t *testing.T) {
	for _, cfg := range []config.PersonalQuotaConf{{}, {DefaultMonthlyPTMicro: 0}, {DefaultMonthlyPTMicro: -1}} {
		if got := config.EffectivePersonalQuotaMicro(cfg); got != 200_000_000 {
			t.Errorf("EffectivePersonalQuotaMicro(%+v) = %d, want 200000000", cfg, got)
		}
	}
	if got := config.EffectivePersonalQuotaMicro(config.PersonalQuotaConf{DefaultMonthlyPTMicro: 500_000_000}); got != 500_000_000 {
		t.Errorf("effective = %d, want 500000000", got)
	}
}
