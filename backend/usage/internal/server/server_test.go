package server_test

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/obslog"
	"github.com/poorCode/sass-platform/backend/usage/internal/config"
	"github.com/poorCode/sass-platform/backend/usage/internal/server"
	"github.com/zeromicro/go-zero/core/logx"
	"github.com/zeromicro/go-zero/core/proc"
	"github.com/zeromicro/go-zero/core/service"
	"github.com/zeromicro/go-zero/core/stores/redis"
	"github.com/zeromicro/go-zero/rest"
)

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	return port
}

func start(t *testing.T, db *sql.DB, rds *redis.Redis) string {
	t.Helper()
	port := freePort(t)
	lc := logx.LogConf{Mode: "console", Level: "error"}
	obslog.ApplyLogConf(&lc, "usage-test")
	c := config.Config{
		RestConf: rest.RestConf{
			ServiceConf: service.ServiceConf{
				Name: "usage-test",
				Log:  lc,
			},
			Host: "127.0.0.1",
			Port: port,
		},
	}
	srv := server.New(c, db, rds)
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.Server.Start()
	}()
	t.Cleanup(func() {
		proc.Shutdown()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
	})
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond); err == nil {
			_ = conn.Close()
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	return "http://" + addr
}

func get(t *testing.T, url string) (int, string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestHTTP_HealthzAndReadyz(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	rds := redis.MustNewRedis(redis.RedisConf{Host: dbtest.RedisAddr(), Type: "node", NonBlock: true, PingTimeout: 100 * time.Millisecond})
	base := start(t, db, rds)
	if code, body := get(t, base+"/healthz"); code != http.StatusOK || body != "{\"status\":\"ok\"}\n" {
		t.Fatalf("healthz = %d %q", code, body)
	}
	if code, body := get(t, base+"/readyz"); code != http.StatusOK || body != "{\"status\":\"ok\"}\n" {
		t.Fatalf("readyz = %d %q", code, body)
	}
	// Unready when Redis is unreachable.
	down := redis.MustNewRedis(redis.RedisConf{Host: closedAddr(t), Type: "node", NonBlock: true, PingTimeout: 100 * time.Millisecond})
	base2 := start(t, db, down)
	if code, _ := get(t, base2+"/readyz"); code != http.StatusServiceUnavailable {
		t.Fatalf("readyz with redis down = %d, want 503", code)
	}
	// /readyz also 503 when the database is unreachable.
	badDB, err := sql.Open("pgx", "postgres://sass:sass@127.0.0.1:1/nope?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = badDB.Close() })
	base3 := start(t, badDB, rds)
	if code, _ := get(t, base3+"/readyz"); code != http.StatusServiceUnavailable {
		t.Fatalf("readyz with db down = %d, want 503", code)
	}
}

func closedAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	return addr
}

// StartBackground runs the consumer + daily jobs (a group-creation loop and
// daily run) and Stop shuts them down cleanly; with nil DB/Redis it is a
// no-op.
func TestProcess_StartBackgroundAndStop(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	rds := redis.MustNewRedis(redis.RedisConf{Host: dbtest.RedisAddr(), Type: "node", NonBlock: true})
	port := freePort(t)
	c := config.Config{
		RestConf: rest.RestConf{
			ServiceConf: service.ServiceConf{Name: "usage-bg", Log: logx.LogConf{Mode: "console", Level: "error"}},
			Host:        "127.0.0.1", Port: port,
		},
		Consumer: config.ConsumerConf{Stream: "metering:bg:test-" + fmt.Sprint(port), DeadLetter: "metering:dead:bg", Group: "usage_bg", Block: 50 * time.Millisecond},
		Jobs:     config.JobsConf{Interval: time.Hour, LookbackDays: 1, ReconcileProjectIDs: []string{"prj_none_bg_" + fmt.Sprint(port)}},
	}
	p := server.New(c, db, rds)
	ctx, cancel := context.WithCancel(context.Background())
	p.StartBackground(ctx)
	time.Sleep(100 * time.Millisecond)
	// Idempotent second call.
	p.StartBackground(ctx)
	cancel()
	p.Stop()
	// A process with nil dependencies is a no-op background (health only).
	p2 := server.New(c, nil, nil)
	p2.StartBackground(context.Background())
	p2.Stop()
}
