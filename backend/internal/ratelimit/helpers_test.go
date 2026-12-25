package ratelimit_test

import (
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// sharedRDS connects to the shared test Redis. Tests isolate their keys with a
// unique project id per test (newProjectID) and never flush the database.
func sharedRDS(t *testing.T) *redis.Redis {
	t.Helper()
	return redis.MustNewRedis(redis.RedisConf{Host: dbtest.RedisAddr(), Type: "node"})
}

// newProjectID returns a unique project id for key isolation on the shared
// Redis.
func newProjectID(t *testing.T) string {
	t.Helper()
	suffix := strings.ToLower(ids.Real(""))
	return "prj_rl_" + suffix
}

// newRequestID returns a unique request id.
func newRequestID(t *testing.T) string {
	t.Helper()
	return ids.Real("req_")
}

func staticQuota(q ratelimit.Quota) ratelimit.QuotaSource {
	return ratelimit.QuotaSourceFunc(func(context.Context, string) (ratelimit.Quota, error) {
		return q, nil
	})
}

func mustAcquire(t *testing.T, l *ratelimit.Limiter, in ratelimit.AcquireInput) *ratelimit.Result {
	t.Helper()
	res, err := l.Acquire(context.Background(), in)
	if err != nil {
		t.Fatalf("Acquire(%s): %v", in.RequestID, err)
	}
	return res
}

// redisGet returns the string value of key or "" when absent.
func redisGet(t *testing.T, rds *redis.Redis, key string) string {
	t.Helper()
	v, err := rds.GetCtx(context.Background(), key)
	if err != nil {
		t.Fatalf("GET %s: %v", key, err)
	}
	return v
}

// redisPttlMs returns the PTTL of key in milliseconds (-2 missing, -1 no TTL).
func redisPttlMs(t *testing.T, rds *redis.Redis, key string) int64 {
	t.Helper()
	v, err := rds.DoCtx(context.Background(), "PTTL", key)
	if err != nil {
		t.Fatalf("PTTL %s: %v", key, err)
	}
	n, ok := v.(int64)
	if !ok {
		t.Fatalf("PTTL %s returned %T (%v)", key, v, v)
	}
	return n
}

// redisZCard returns the cardinality of a sorted set (0 when absent).
func redisZCard(t *testing.T, rds *redis.Redis, key string) int64 {
	t.Helper()
	v, err := rds.DoCtx(context.Background(), "ZCARD", key)
	if err != nil {
		t.Fatalf("ZCARD %s: %v", key, err)
	}
	n, ok := v.(int64)
	if !ok {
		t.Fatalf("ZCARD %s returned %T (%v)", key, v, v)
	}
	return n
}

// redisDel deletes test keys in cleanup.
func redisDel(t *testing.T, rds *redis.Redis, keys ...string) {
	t.Helper()
	if len(keys) == 0 {
		return
	}
	t.Cleanup(func() {
		_, _ = rds.DelCtx(context.Background(), keys...)
	})
}

// cleanupProject registers deletion of the documented key layout for a
// project when the test finishes (only the fixed keys; slice keys expire by
// TTL and are matched via SCAN in cleanup).
func cleanupProject(t *testing.T, rds *redis.Redis, projectID string) {
	t.Helper()
	t.Cleanup(func() {
		ctx := context.Background()
		var keys []string
		keys = append(keys,
			ratelimit.ConcurrencyKey(projectID),
			ratelimit.ConcurrencyExpiryKey(projectID),
			ratelimit.RPMKey(projectID),
			ratelimit.TPMTotalKey(projectID),
			ratelimit.QuotaCacheKey(projectID),
		)
		patterns := []string{
			"rl:conc:lease:" + projectID + ":*",
			ratelimit.TPMSlicePrefix(projectID) + "*",
			ratelimit.MonthlyQuotaPrefix(projectID) + "*",
		}
		var cur uint64
		for _, pat := range patterns {
			for {
				ks, next, err := rds.ScanCtx(ctx, cur, pat, 500)
				if err != nil {
					break
				}
				keys = append(keys, ks...)
				if next == 0 {
					break
				}
				cur = next
			}
		}
		_, _ = rds.DelCtx(ctx, keys...)
	})
}

// waitFor polls cond until it returns true or the timeout elapses.
func waitFor(t *testing.T, timeout time.Duration, cond func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return cond()
}

func mustParseInt(t *testing.T, s string) int64 {
	t.Helper()
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		t.Fatalf("parse %q: %v", s, err)
	}
	return n
}

func errorsIs(err, target error) bool { return errors.Is(err, target) }

// redisInt returns the integer value of key, treating a missing key as 0
// (the Lua scripts delete zeroed counters).
func redisInt(t *testing.T, rds *redis.Redis, key string) int64 {
	t.Helper()
	v := redisGet(t, rds, key)
	if v == "" {
		return 0
	}
	return mustParseInt(t, v)
}

// redisNowMs returns the current Redis server time in milliseconds (the same
// clock the Lua scripts use).
func redisNowMs(t *testing.T, rds *redis.Redis, _ ...string) int64 {
	t.Helper()
	v, err := rds.DoCtx(context.Background(), "TIME")
	if err != nil {
		t.Fatalf("TIME: %v", err)
	}
	parts, ok := v.([]any)
	if !ok || len(parts) != 2 {
		t.Fatalf("TIME returned %T (%v)", v, v)
	}
	sec, ok1 := toInt64Any(parts[0])
	usec, ok2 := toInt64Any(parts[1])
	if !ok1 || !ok2 {
		t.Fatalf("TIME returned unexpected parts %T %T", parts[0], parts[1])
	}
	return sec*1000 + usec/1000
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func contains(s, sub string) bool { return strings.Contains(s, sub) }

// tcpProxy forwards connections to a target address; Close stops accepting
// and drops active connections, simulating an unreachable Redis after a live
// acquire.
type tcpProxy struct {
	ln     net.Listener
	target string
	mu     sync.Mutex
	conns  []net.Conn
	closed bool
}

func newTCPProxy(t *testing.T, target string) *tcpProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &tcpProxy{ln: ln, target: target}
	go p.serve()
	t.Cleanup(p.Close)
	return p
}

func (p *tcpProxy) Addr() string { return p.ln.Addr().String() }

func (p *tcpProxy) serve() {
	for {
		c, err := p.ln.Accept()
		if err != nil {
			return
		}
		go func(c net.Conn) {
			up, err := net.Dial("tcp", p.target)
			if err != nil {
				_ = c.Close()
				return
			}
			p.mu.Lock()
			if p.closed {
				p.mu.Unlock()
				_ = c.Close()
				_ = up.Close()
				return
			}
			p.conns = append(p.conns, c, up)
			p.mu.Unlock()
			go func() { _, _ = io.Copy(up, c); _ = up.Close() }()
			_, _ = io.Copy(c, up)
			_ = c.Close()
		}(c)
	}
}

func (p *tcpProxy) Close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	conns := p.conns
	p.conns = nil
	p.mu.Unlock()
	_ = p.ln.Close()
	for _, c := range conns {
		_ = c.Close()
	}
}

// closedRedis returns a go-zero Redis client pointed at an address with
// nothing listening (connection refused).
func closedRedis(t *testing.T) *redis.Redis {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return redis.MustNewRedis(redis.RedisConf{Host: addr, Type: "node", NonBlock: true, PingTimeout: 100 * time.Millisecond})
}

// liveRedisViaProxy returns a Redis client routed through a stoppable proxy.
func liveRedisViaProxy(t *testing.T) (*redis.Redis, *tcpProxy) {
	t.Helper()
	p := newTCPProxy(t, dbtest.RedisAddr())
	rds := redis.MustNewRedis(redis.RedisConf{Host: p.Addr(), Type: "node", NonBlock: true, PingTimeout: 100 * time.Millisecond})
	return rds, p
}

func toInt64Any(v any) (int64, bool) {
	switch x := v.(type) {
	case int64:
		return x, true
	case string:
		n, err := strconv.ParseInt(x, 10, 64)
		return n, err == nil
	case []byte:
		n, err := strconv.ParseInt(string(x), 10, 64)
		return n, err == nil
	default:
		return 0, false
	}
}
