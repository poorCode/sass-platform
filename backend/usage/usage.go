// Command usage is the G4 metering deployment unit (IMP-12,
// docs/architecture/data-plane-gateway.md §6, docs/implementation-plan.md):
//
//   - consumes the `metering:events` Redis Stream consumer group, writing
//     usage_events / call_records and incrementing usage_aggregates in one
//     transaction per batch, with XAUTOCLAIM reclaim and dead-lettering;
//   - runs the daily scheduled tasks (usage_aggregates rebuild, monthly quota
//     reconciliation, retention cleanup, catalog/Router probe);
//   - exposes only /healthz and /readyz on its main port (no public ingress;
//     metrics on the go-zero DevServer port).
package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" database/sql driver
	"github.com/poorCode/sass-platform/backend/internal/obslog"
	"github.com/poorCode/sass-platform/backend/usage/internal/config"
	"github.com/poorCode/sass-platform/backend/usage/internal/server"
	"github.com/zeromicro/go-zero/core/conf"
	"github.com/zeromicro/go-zero/core/logc"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

var configFile = flag.String("f", "etc/usage.yaml", "the config file")

func main() {
	flag.Parse()

	var c config.Config
	conf.MustLoad(*configFile, &c, conf.UseEnv())

	db, err := sql.Open("pgx", c.DatabaseURL)
	if err != nil {
		panic(fmt.Errorf("usage: open database: %w", err))
	}
	defer db.Close()
	if err := db.Ping(); err != nil {
		panic(fmt.Errorf("usage: connect to database: %w", err))
	}

	rds, err := redis.NewRedis(c.Redis)
	if err != nil {
		panic(fmt.Errorf("usage: connect to redis: %w", err))
	}

	proc := server.New(c, db, rds)
	// JSON stdout logs scrubbed through redact.Scrub (T-OBS-02).
	obslog.InstallWriter()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	proc.StartBackground(ctx)

	// Stop background loops when the rest server exits (SIGTERM → go-zero
	// graceful stop).
	go func() {
		<-ctx.Done()
		logc.Infof(context.Background(), "usage: shutting down")
	}()

	fmt.Printf("Starting usage service at %s:%d...\n", c.Host, c.Port)
	proc.Server.Start()
	proc.Stop()
}
