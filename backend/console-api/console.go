// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package main

import (
	"database/sql"
	"flag"
	"fmt"
	"os"

	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" database/sql driver
	"github.com/poorCode/sass-platform/backend/console-api/internal/config"
	"github.com/poorCode/sass-platform/backend/console-api/internal/server"
	"github.com/poorCode/sass-platform/backend/internal/obslog"

	"github.com/zeromicro/go-zero/core/conf"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

var configFile = flag.String("f", "etc/console-api.yaml", "the config file")

func main() {
	// Test-only subcommand (docs/operations/testing-strategy.md §6): reachable
	// only when explicitly selected as the first argument, never from the
	// server's default behaviour.
	if len(os.Args) > 1 && os.Args[1] == "seed" {
		os.Exit(runSeed(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "drop-e2e-db" {
		os.Exit(runDropE2EDB(os.Args[2:], os.Stdout, os.Stderr))
	}

	flag.Parse()

	var c config.Config
	conf.MustLoad(*configFile, &c, conf.UseEnv())
	db, err := sql.Open("pgx", c.DatabaseURL)
	if err != nil {
		panic(fmt.Errorf("console-api: open database: %w", err))
	}
	defer db.Close()
	if err := db.Ping(); err != nil {
		panic(fmt.Errorf("console-api: connect to database: %w", err))
	}

	rds, err := redis.NewRedis(c.Redis)
	if err != nil {
		panic(fmt.Errorf("console-api: connect to redis: %w", err))
	}

	srv := server.New(c, db, rds)
	// JSON stdout logs scrubbed through redact.Scrub (T-OBS-02).
	obslog.InstallWriter()
	defer srv.Stop()

	fmt.Printf("Starting server at %s:%d...\n", c.Host, c.Port)
	srv.Start()
}
