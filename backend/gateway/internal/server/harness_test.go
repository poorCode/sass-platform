package server_test

import (
	"database/sql"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/gateway/internal/config"
	"github.com/poorCode/sass-platform/backend/gateway/internal/server"
	"github.com/poorCode/sass-platform/backend/internal/apikey"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// fullEnv is the gateway integration-test harness with real PG (temp DB) and
// Redis (shared test instance; never FLUSHDB) plus a seeded active org,
// project, API key and model catalog.
type fullEnv struct {
	*env
	db      *sql.DB
	rds     *redis.Redis
	orgID   string
	projID  string
	keyID   string
	key     string
	keyHash string
	clk     *clock.Fake
}

func startFullServer(t *testing.T, opts ...func(*config.Config, *fullEnv)) *fullEnv {
	t.Helper()
	db, _ := dbtest.TempDB(t)
	suffix := strings.ToLower(ids.Real("g_"))
	key, hash, last4 := apikey.Generate()
	fe := &fullEnv{
		db:      db,
		orgID:   "org_" + suffix,
		projID:  "prj_" + suffix,
		keyID:   "key_" + suffix,
		key:     key,
		keyHash: hash,
		clk:     clock.NewFake(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)),
	}
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO organizations (id, name, status) VALUES ($1, 'Acme', 'active')`, []any{fe.orgID}},
		{`INSERT INTO projects (id, org_id, name, status) VALUES ($1, $2, 'Default', 'active')`, []any{fe.projID, fe.orgID}},
		{`INSERT INTO api_keys (key_id, org_id, project_id, name, key_hash, last4, status, created_by)
			VALUES ($1, $2, $3, 'default', $4, $5, 'active', 'usr_test')`, []any{fe.keyID, fe.orgID, fe.projID, fe.keyHash, last4}},
		{`INSERT INTO models (id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens, status, created_at)
			VALUES ('mdl_active', 'gpt-x', 'openai', 'openai/gpt-x', $1, 128000, 4096, 'active', $2)`,
			[]any{[]string{"text"}, time.Unix(1730000000, 0).UTC()}},
		{`INSERT INTO models (id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens, status, created_at)
			VALUES ('mdl_dep', 'embed-x', 'internal', 'internal/embed-x', $1, 8192, 512, 'deprecated', $2)`,
			[]any{[]string{"embeddings"}, time.Unix(1730000001, 0).UTC()}},
		{`INSERT INTO models (id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens, status, created_at)
			VALUES ('mdl_disabled', 'off-x', 'openai', 'openai/off-x', $1, 128000, 4096, 'disabled', $2)`,
			[]any{[]string{"text"}, time.Unix(1730000002, 0).UTC()}},
		{`INSERT INTO models (id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens, status, created_at)
			VALUES ('mdl_retired', 'old-x', 'openai', 'openai/old-x', $1, 128000, 4096, 'retired', $2)`,
			[]any{[]string{"text"}, time.Unix(1730000003, 0).UTC()}},
	} {
		if _, err := db.Exec(q.sql, q.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}

	port := freePort(t)
	c := config.Config{
		RestConf:    restConf(port),
		DatabaseURL: dbtest.DatabaseURL(),
		Redis:       redis.RedisConf{Host: dbtest.RedisAddr(), Type: "node"},
		Router: config.RouterConf{
			ServiceToken:     "test-service-token",
			TokenHeader:      "X-Platform-Service-Token",
			ConnectTimeout:   5 * time.Second,
			NonStreamTimeout: 5 * time.Second,
		},
		// Fast catalog:version polling so tests observe snapshot refreshes
		// within ~20ms without waiting for the 30s periodic refresh.
		Catalog: config.CatalogConf{
			RefreshInterval:     30 * time.Second,
			VersionPollInterval: 20 * time.Millisecond,
		},
	}
	for _, opt := range opts {
		opt(&c, fe)
	}
	if c.Redis.Host == "" {
		c.Redis = redis.RedisConf{Host: dbtest.RedisAddr(), Type: "node", NonBlock: true}
	}
	fe.rds = dbtest.RedisFromConf(t, c.Redis)
	srv := server.NewWithClock(c, db, fe.rds, fe.clk)
	fe.env = &env{t: t}
	startAndWait(t, srv, port, fe.env)
	return fe
}

// newEnvT creates a bare env for helpers.
func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	return addr
}

// decodeJSON parses body into v.
func decodeJSON(t *testing.T, body []byte, v any) {
	t.Helper()
	if err := json.Unmarshal(body, v); err != nil {
		t.Fatalf("decode JSON: %v (%s)", err, body)
	}
}

func authHeader(key string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + key}
}

// errFromBody decodes the error envelope into a small struct.
type errBody struct {
	Error struct {
		Message   string  `json:"message"`
		Type      string  `json:"type"`
		Param     *string `json:"param"`
		Code      string  `json:"code"`
		RequestID *string `json:"request_id"`
	} `json:"error"`
}

func decodeErr(t *testing.T, body []byte) errBody {
	t.Helper()
	var e errBody
	decodeJSON(t, body, &e)
	return e
}

var _ = http.MethodGet
