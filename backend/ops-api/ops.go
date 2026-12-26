// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package main

import (
	"database/sql"
	"flag"
	"fmt"

	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" database/sql driver
	"github.com/poorCode/sass-platform/backend/internal/obslog"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/config"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/server"

	"github.com/zeromicro/go-zero/core/conf"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

var configFile = flag.String("f", "etc/ops-api.yaml", "the config file")

func main() {
	flag.Parse()

	var c config.Config
	conf.MustLoad(*configFile, &c, conf.UseEnv())

	db, err := sql.Open("pgx", c.DatabaseURL)
	if err != nil {
		panic(fmt.Errorf("ops-api: open database: %w", err))
	}
	defer db.Close()
	if err := db.Ping(); err != nil {
		panic(fmt.Errorf("ops-api: connect to database: %w", err))
	}

	rds, err := redis.NewRedis(c.Redis)
	if err != nil {
		panic(fmt.Errorf("ops-api: connect to redis: %w", err))
	}

	srv := server.New(c, db, rds)
	// JSON stdout logs scrubbed through redact.Scrub (T-OBS-02).
	obslog.InstallWriter()
	defer srv.Stop()

	fmt.Printf("Starting server at %s:%d...\n", c.Host, c.Port)
	srv.Start()
}
