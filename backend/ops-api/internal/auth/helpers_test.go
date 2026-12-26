package auth_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/partition"
	"github.com/poorCode/sass-platform/backend/internal/password"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/auth"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

const testSecret = "ops-test-session-secret"

type fixture struct {
	db     *sql.DB
	rds    *redis.Redis
	clk    *clock.Fake
	svc    *auth.Service
	opuID  string
	email  string
	pw     string
	ip     string
	suffix string
}

func newTestRedis(t *testing.T) *redis.Redis {
	t.Helper()
	return redis.MustNewRedis(redis.RedisConf{Host: dbtest.RedisAddr(), Type: "node"})
}

func seedOpsAdmin(t *testing.T) *fixture {
	t.Helper()
	db, _ := dbtest.TempDB(t)
	rds := newTestRedis(t)
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	seedAuditPartitions(t, db, now)
	suffix := strings.ToLower(ids.Real("t_"))
	f := &fixture{
		db:     db,
		rds:    rds,
		clk:    clock.NewFake(now),
		opuID:  ids.Real("opu_"),
		email:  "ops-" + suffix + "@example.com",
		pw:     "correct-horse-battery",
		ip:     "10." + suffix + ".1",
		suffix: suffix,
	}
	hash, err := password.Hash(f.pw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO ops_users (ops_user_id, email, password_hash, status) VALUES ($1, $2, $3, 'active')`,
		f.opuID, f.email, hash); err != nil {
		t.Fatalf("seed ops user: %v", err)
	}
	f.svc = auth.NewService(db, rds, f.clk, auth.Config{
		SessionSecret:    testSecret,
		IdleTTL:          30 * time.Minute,
		AbsoluteTTL:      8 * time.Hour,
		LoginMaxFailures: 10,
		LoginWindow:      15 * time.Minute,
	})
	return f
}

func (f *fixture) svcWith(maxFailures int, window time.Duration) *auth.Service {
	return auth.NewService(f.db, f.rds, f.clk, auth.Config{
		SessionSecret:    testSecret,
		IdleTTL:          30 * time.Minute,
		AbsoluteTTL:      8 * time.Hour,
		LoginMaxFailures: maxFailures,
		LoginWindow:      window,
	})
}

// seedAuditPartitions provisions the audit monthly partitions for the fake
// clock month used by the fixtures: with the audit writer now following the
// injected clock (review A19), rows land in the fixed fake-clock month and
// must have a partition (the real current month's partitions are created by
// the migrations for every brand-new TempDB, but the fixtures pin 2026-06-01).
func seedAuditPartitions(t *testing.T, db *sql.DB, now time.Time) {
	t.Helper()
	for i := 0; i < 4; i++ {
		for _, table := range []string{"audit_events", "ops_audit_events"} {
			if _, err := partition.EnsureMonth(context.Background(), db, table, now.AddDate(0, i, 0)); err != nil {
				t.Fatalf("ensure %s partition: %v", table, err)
			}
		}
	}
}
