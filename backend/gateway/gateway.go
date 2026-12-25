// Command gateway is the data-plane /v1 API gateway
// (docs/architecture/data-plane-gateway.md §1): a stateless go-zero
// rest.Server with explicit per-route handlers that authenticates API keys,
// validates the model catalog, applies quota/rate limits and forwards
// non-streaming chat completions and embeddings to the upstream Router.
package main

import (
	"database/sql"
	"flag"
	"fmt"

	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" database/sql driver
	"github.com/poorCode/sass-platform/backend/gateway/internal/config"
	"github.com/poorCode/sass-platform/backend/gateway/internal/server"
	"github.com/poorCode/sass-platform/backend/internal/obslog"
	"github.com/zeromicro/go-zero/core/conf"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

var configFile = flag.String("f", "etc/gateway.yaml", "the config file")

func main() {
	flag.Parse()

	var c config.Config
	conf.MustLoad(*configFile, &c, conf.UseEnv())
	db, err := sql.Open("pgx", c.DatabaseURL)
	if err != nil {
		panic(fmt.Errorf("gateway: open database: %w", err))
	}
	defer db.Close()
	if err := db.Ping(); err != nil {
		panic(fmt.Errorf("gateway: connect to database: %w", err))
	}

	rds, err := redis.NewRedis(c.Redis)
	if err != nil {
		panic(fmt.Errorf("gateway: connect to redis: %w", err))
	}

	srv := server.New(c, db, rds)
	// JSON stdout logs scrubbed through redact.Scrub (T-OBS-02).
	obslog.InstallWriter()
	defer srv.Stop()

	fmt.Printf("Starting server at %s:%d...\n", c.Host, c.Port)
	srv.Start()
}
