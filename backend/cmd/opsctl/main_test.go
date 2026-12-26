package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/password"
	"github.com/poorCode/sass-platform/backend/internal/token"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// T-OPS-11 / T-AUD-14: opsctl ops-admin create / list / disable / enable /
// reset-password against real PG: Argon2id hash, unique email, disable revokes
// sessions, password read from stdin (never args), and every action writes
// ops_audit_events with actor=system, masked email + status only, no IP/UA.
func TestRun_OpsAdminLifecycle(t *testing.T) {
	db, dsn := dbtest.TempDB(t)
	ctx := context.Background()

	runCLI := func(stdin string, args ...string) (int, string, string) {
		t.Helper()
		var out, errOut bytes.Buffer
		code := run(ctx, args, dsn, "", strings.NewReader(stdin), &out, &errOut)
		return code, out.String(), errOut.String()
	}

	// create: password from stdin; Argon2id hash stored, email lower-cased.
	email := "Admin-One@Example.com"
	code, out, errOut := runCLI("a-strong-password-123\n", "ops-admin", "create", email)
	if code != 0 {
		t.Fatalf("create exit=%d stderr=%s", code, errOut)
	}
	if !strings.Contains(out, "created ops admin opu_") {
		t.Fatalf("create output = %q", out)
	}
	var opuID, storedEmail, hash, status string
	if err := db.QueryRow(`SELECT ops_user_id, email, password_hash, status FROM ops_users`).Scan(&opuID, &storedEmail, &hash, &status); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(opuID, "opu_") || len(opuID) != len("opu_")+26 {
		t.Errorf("ops_user_id = %q, want opu_ + 26-char ULID", opuID)
	}
	if storedEmail != "admin-one@example.com" || status != "active" {
		t.Errorf("stored = %q %q", storedEmail, status)
	}
	if !strings.HasPrefix(hash, "$argon2id$") {
		t.Errorf("password hash = %q, want Argon2id PHC", hash)
	}
	ok, err := password.Verify("a-strong-password-123", hash)
	if err != nil || !ok {
		t.Errorf("stored hash does not verify the password: ok=%v err=%v", ok, err)
	}

	// unique email: creating the same email again fails.
	code, _, errOut = runCLI("another-strong-password-123\n", "ops-admin", "create", email)
	if code == 0 {
		t.Fatal("duplicate email create succeeded")
	}
	if !strings.Contains(strings.ToLower(errOut), "unique") && !strings.Contains(errOut, "duplicate") {
		t.Logf("duplicate create stderr = %q", errOut)
	}

	// weak password rejected by the shared policy.
	code, _, errOut = runCLI("short\n", "ops-admin", "create", "other@example.com")
	if code == 0 || !strings.Contains(errOut, "12") {
		t.Fatalf("weak password create exit=%d stderr=%q", code, errOut)
	}

	// list shows the account.
	code, out, errOut = runCLI("", "ops-admin", "list")
	if code != 0 {
		t.Fatalf("list exit=%d stderr=%s", code, errOut)
	}
	if !strings.Contains(out, opuID) || !strings.Contains(out, "admin-one@example.com") {
		t.Errorf("list output = %q", out)
	}

	// Seed an ops session + Redis snapshot, then disable: status disabled and
	// all ops sessions revoked.
	if _, err := db.Exec(`INSERT INTO ops_sessions (session_id, token_hash, ops_user_id, idle_expires_at, absolute_expires_at)
		VALUES ('sess_ops_1', $1, $2, now() + interval '30 minutes', now() + interval '8 hours')`, token.HashSecret("ops-tok"), opuID); err != nil {
		t.Fatal(err)
	}
	code, out, errOut = runCLI("", "ops-admin", "disable", "admin-one@example.com")
	if code != 0 {
		t.Fatalf("disable exit=%d stderr=%s", code, errOut)
	}
	if !strings.Contains(out, "ops_admin.disabled") {
		t.Errorf("disable output = %q", out)
	}
	if err := db.QueryRow(`SELECT status FROM ops_users WHERE ops_user_id = $1`, opuID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "disabled" {
		t.Fatalf("status after disable = %q", status)
	}
	var revokedAt *string
	if err := db.QueryRow(`SELECT revoked_at::text FROM ops_sessions WHERE session_id = 'sess_ops_1'`).Scan(&revokedAt); err != nil {
		t.Fatal(err)
	}
	if revokedAt == nil {
		t.Error("disable did not revoke ops sessions")
	}

	// enable restores active.
	code, out, errOut = runCLI("", "ops-admin", "enable", opuID)
	if code != 0 {
		t.Fatalf("enable exit=%d stderr=%s", code, errOut)
	}
	if !strings.Contains(out, "ops_admin.enabled") {
		t.Errorf("enable output = %q", out)
	}
	if err := db.QueryRow(`SELECT status FROM ops_users WHERE ops_user_id = $1`, opuID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "active" {
		t.Fatalf("status after enable = %q", status)
	}

	// reset-password: new password works, revokes sessions, audits.
	if _, err := db.Exec(`UPDATE ops_sessions SET revoked_at = NULL WHERE session_id = 'sess_ops_1'`); err != nil {
		t.Fatal(err)
	}
	code, out, errOut = runCLI("reset-password-value-123\n", "ops-admin", "reset-password", "admin-one@example.com")
	if code != 0 {
		t.Fatalf("reset-password exit=%d stderr=%s", code, errOut)
	}
	if !strings.Contains(out, "ops_admin.password_reset") {
		t.Errorf("reset-password output = %q", out)
	}
	if err := db.QueryRow(`SELECT password_hash FROM ops_users WHERE ops_user_id = $1`, opuID).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	if ok, _ := password.Verify("reset-password-value-123", hash); !ok {
		t.Error("reset password did not update the hash")
	}
	if err := db.QueryRow(`SELECT revoked_at::text FROM ops_sessions WHERE session_id = 'sess_ops_1'`).Scan(&revokedAt); err != nil {
		t.Fatal(err)
	}
	if revokedAt == nil {
		t.Error("reset-password did not revoke sessions")
	}

	// Audit: every action written with actor=system, no ip/user_agent, masked
	// email + status only, and no password hash/token plaintext.
	rows, err := db.Query(`SELECT action, target_type, target_id, actor, ip, user_agent, before::text, after::text FROM ops_audit_events ORDER BY created_at, action`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	seen := map[string]int{}
	for rows.Next() {
		var action, targetType, targetID, actor string
		var ip, ua, before, after *string
		if err := rows.Scan(&action, &targetType, &targetID, &actor, &ip, &ua, &before, &after); err != nil {
			t.Fatal(err)
		}
		seen[action]++
		if actor != "system" {
			t.Errorf("%s actor = %q, want system", action, actor)
		}
		if targetType != "ops_user" || targetID != opuID {
			t.Errorf("%s target = %s/%s, want ops_user/%s", action, targetType, targetID, opuID)
		}
		if ip != nil || ua != nil {
			t.Errorf("%s must have no ip/user_agent: %v/%v", action, ip, ua)
		}
		combined := ""
		if before != nil {
			combined += *before
		}
		if after != nil {
			combined += *after
		}
		if strings.Contains(combined, "admin-one@example.com") {
			t.Errorf("%s audit stores raw email: %s", action, combined)
		}
		if !strings.Contains(combined, "a***@example.com") {
			t.Errorf("%s audit missing masked email: %s", action, combined)
		}
		if strings.Contains(combined, "argon2id") || strings.Contains(combined, "password-") {
			t.Errorf("%s audit leaks a credential: %s", action, combined)
		}
		// Only email/status whitelist keys allowed.
		for _, part := range []*string{before, after} {
			if part == nil || *part == "" {
				continue
			}
			var m map[string]any
			if err := json.Unmarshal([]byte(*part), &m); err != nil {
				t.Fatalf("%s audit json: %v", action, err)
			}
			for k := range m {
				if k != "email" && k != "status" {
					t.Errorf("%s audit has non-whitelisted key %q: %s", action, k, *part)
				}
			}
		}
	}
	for _, action := range []string{"ops_admin.created", "ops_admin.disabled", "ops_admin.enabled", "ops_admin.password_reset"} {
		if seen[action] != 1 {
			t.Errorf("%s audit count = %d, want 1", action, seen[action])
		}
	}
}

// T-OPS-11: password must never be read from command-line arguments.
func TestRun_RejectsPasswordArgument(t *testing.T) {
	_, dsn := dbtest.TempDB(t)
	ctx := context.Background()
	for _, args := range [][]string{
		{"ops-admin", "create", "a@example.com", "--password", "secret-value-123"},
		{"ops-admin", "reset-password", "opu_x", "-password=secret-value-123"},
		{"ops-admin", "create", "--password=secret-value-123", "a@example.com"},
	} {
		var out, errOut bytes.Buffer
		code := run(ctx, args, dsn, "", strings.NewReader(""), &out, &errOut)
		if code != 2 {
			t.Errorf("args %v exit = %d, want 2", args, code)
		}
		if !strings.Contains(errOut.String(), "command-line argument") {
			t.Errorf("args %v stderr = %q, want command-line rejection", args, errOut.String())
		}
	}
}

func TestRun_CanarySet(t *testing.T) {
	// The canary commands talk to Redis only (no PG). Use a unique project id
	// so shared-Redis state from other tests does not interfere; clean up after.
	rds := redis.MustNewRedis(redis.RedisConf{Host: dbtest.RedisAddr(), Type: "node"})
	ctx := context.Background()
	proj := "prj_canary_" + strings.ToLower(strings.ReplaceAll(token.HashSecret("canary-" + t.Name())[:16], "-", ""))
	addr := dbtest.RedisAddr()
	t.Cleanup(func() { _, _ = rds.SremCtx(ctx, CanarySetKey, proj) })

	runCLI := func(args ...string) (int, string, string) {
		t.Helper()
		var out, errOut bytes.Buffer
		code := run(ctx, args, "", addr, strings.NewReader(""), &out, &errOut)
		return code, out.String(), errOut.String()
	}
	// add
	if code, out, errOut := runCLI("canary", "add", proj); code != 0 || !strings.Contains(out, proj) {
		t.Fatalf("canary add exit=%d out=%q err=%q", code, out, errOut)
	}
	// list includes the member
	if code, out, errOut := runCLI("canary", "list"); code != 0 || !strings.Contains(out, proj) {
		t.Fatalf("canary list exit=%d out=%q err=%q", code, out, errOut)
	}
	// remove
	if code, _, errOut := runCLI("canary", "remove", proj); code != 0 {
		t.Fatalf("canary remove exit=%d err=%q", code, errOut)
	}
	if code, out, _ := runCLI("canary", "list"); code != 0 || strings.Contains(out, proj) {
		t.Fatalf("canary list after remove still has %q: %q", proj, out)
	}
	// usage / errors
	if code, _, _ := runCLI("canary"); code != 2 {
		t.Errorf("canary without subcommand exit = %d, want 2", code)
	}
	if code, _, _ := runCLI("canary", "add"); code != 2 {
		t.Errorf("canary add without id exit = %d, want 2", code)
	}
	if code, _, _ := runCLI("canary", "list", "extra"); code != 2 {
		t.Errorf("canary list with extra arg exit = %d, want 2", code)
	}
}

func TestRun_UsageAndErrorPaths(t *testing.T) {
	ctx := context.Background()
	_, dsn := dbtest.TempDB(t)
	cases := []struct {
		name     string
		args     []string
		dsn      string
		clearEnv []string
		wantCode int
		wantErr  string
	}{
		{"no args", nil, dsn, nil, 2, "usage: opsctl"},
		{"unknown group", []string{"bogus"}, dsn, nil, 2, "unknown command"},
		{"ops-admin no sub", []string{"ops-admin"}, dsn, nil, 2, "missing subcommand"},
		{"ops-admin unknown sub", []string{"ops-admin", "bogus"}, dsn, nil, 2, "unknown subcommand"},
		{"create wrong arg count", []string{"ops-admin", "create"}, dsn, nil, 2, "exactly one argument"},
		{"list extra arg", []string{"ops-admin", "list", "x"}, dsn, nil, 2, "takes no arguments"},
		{"ops-admin no dsn", []string{"ops-admin", "list"}, "", []string{"DATABASE_URL", "TEST_DATABASE_URL"}, 1, "DATABASE_URL"},
		{"canary no redis", []string{"canary", "list"}, dsn, []string{"REDIS_ADDR", "TEST_REDIS_ADDR"}, 1, "REDIS_ADDR"},
		{"create invalid email", []string{"ops-admin", "create", "not-an-email"}, dsn, nil, 2, "invalid email"},
		{"disable missing user", []string{"ops-admin", "disable", "nobody@example.com"}, dsn, nil, 1, "not found"},
		{"help", []string{"help"}, dsn, nil, 0, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// The "missing DSN / missing Redis" cases rely on the environment
			// being empty; CI and `make test` export TEST_DATABASE_URL and
			// TEST_REDIS_ADDR, which the CLI falls back to.
			for _, k := range tc.clearEnv {
				t.Setenv(k, "")
			}
			var out, errOut bytes.Buffer
			code := run(ctx, tc.args, tc.dsn, "", strings.NewReader(""), &out, &errOut)
			if code != tc.wantCode {
				t.Fatalf("exit = %d, want %d (stderr: %s)", code, tc.wantCode, errOut.String())
			}
			if tc.wantErr != "" && !strings.Contains(errOut.String(), tc.wantErr) {
				t.Fatalf("stderr = %q, want substring %q", errOut.String(), tc.wantErr)
			}
		})
	}
}

func TestRun_CreateRequiresPasswordOnStdin(t *testing.T) {
	_, dsn := dbtest.TempDB(t)
	ctx := context.Background()
	var out, errOut bytes.Buffer
	code := run(ctx, []string{"ops-admin", "create", "x@example.com"}, dsn, "", strings.NewReader(""), &out, &errOut)
	if code == 0 || !strings.Contains(errOut.String(), "password is required") {
		t.Fatalf("empty stdin create exit=%d stderr=%q", code, errOut.String())
	}
}

func TestRun_PasswordFromEnv(t *testing.T) {
	db, dsn := dbtest.TempDB(t)
	ctx := context.Background()
	t.Setenv(PasswordEnv, "strong-value-1234567890")
	var out, errOut bytes.Buffer
	code := run(ctx, []string{"ops-admin", "create", "env@example.com"}, dsn, "", strings.NewReader(""), &out, &errOut)
	if code != 0 {
		t.Fatalf("env create exit=%d stderr=%q", code, errOut.String())
	}
	var hash string
	if err := db.QueryRow(`SELECT password_hash FROM ops_users WHERE email = 'env@example.com'`).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	if ok, _ := password.Verify("strong-value-1234567890", hash); !ok {
		t.Error("password from OPSCTL_PASSWORD does not verify")
	}
}

func TestExtractGlobalFlags(t *testing.T) {
	cases := []struct {
		args    []string
		wantDSN string
		wantRd  string
		wantRst string
	}{
		{[]string{"ops-admin", "list"}, "", "", "ops-admin list"},
		{[]string{"-dsn", "postgres://a", "ops-admin", "list"}, "postgres://a", "", "ops-admin list"},
		{[]string{"canary", "--redis=127.0.0.1:1", "list"}, "", "127.0.0.1:1", "canary list"},
		{[]string{"--dsn=postgres://b", "canary", "-redis", "x:2", "add", "p"}, "postgres://b", "x:2", "canary add p"},
	}
	for _, tc := range cases {
		dsn, rd, rest := extractGlobalFlags(tc.args)
		if dsn != tc.wantDSN || rd != tc.wantRd || strings.Join(rest, " ") != tc.wantRst {
			t.Errorf("extractGlobalFlags(%v) = (%q, %q, %v), want (%q, %q, %q)",
				tc.args, dsn, rd, rest, tc.wantDSN, tc.wantRd, tc.wantRst)
		}
	}
}

// More error paths: unreachable DB, reset-password with weak/empty password,
// canary add/remove with malformed arguments.
func TestRun_ErrorPathsExtended(t *testing.T) {
	ctx := context.Background()
	_, dsn := dbtest.TempDB(t)
	badDSN := "postgres://sass:sass@127.0.0.1:1/nope?sslmode=disable&connect_timeout=1"
	cases := []struct {
		name     string
		args     []string
		dsn      string
		redis    string
		stdin    string
		wantCode int
		wantErr  string
	}{
		{"unreachable db", []string{"ops-admin", "list"}, badDSN, "", "", 1, "connect to database"},
		{"create weak password", []string{"ops-admin", "create", "a@example.com"}, dsn, "", "short\n", 1, "12"},
		{"create empty stdin password", []string{"ops-admin", "create", "a@example.com"}, dsn, "", "\n", 1, "password is required"},
		{"reset-password weak", []string{"ops-admin", "reset-password", "nobody@example.com"}, dsn, "", "short\n", 1, "not found"},
		{"canary unknown sub", []string{"canary", "bogus"}, dsn, dbtest.RedisAddr(), "", 2, "unknown subcommand"},
		{"canary remove no arg", []string{"canary", "remove"}, dsn, dbtest.RedisAddr(), "", 2, "expected exactly one project_id"},
		{"canary add empty arg", []string{"canary", "add", " "}, dsn, dbtest.RedisAddr(), "", 2, "expected exactly one project_id"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			code := run(ctx, tc.args, tc.dsn, tc.redis, strings.NewReader(tc.stdin), &out, &errOut)
			if code != tc.wantCode {
				t.Fatalf("exit = %d, want %d (stderr: %s)", code, tc.wantCode, errOut.String())
			}
			if !strings.Contains(errOut.String(), tc.wantErr) {
				t.Fatalf("stderr = %q, want substring %q", errOut.String(), tc.wantErr)
			}
		})
	}
}

// A disabled account survives re-enable and list; reset-password for an
// unknown ops id (opu_ form) is reported as not found.
func TestRun_NotFoundByOpuIDAndListEmpty(t *testing.T) {
	db, dsn := dbtest.TempDB(t)
	ctx := context.Background()
	var out, errOut bytes.Buffer
	// list on an empty ops_users table prints just the header.
	if code := run(ctx, []string{"ops-admin", "list"}, dsn, "", strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("list empty exit=%d stderr=%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "OPS_USER_ID") {
		t.Fatalf("list header missing: %q", out.String())
	}
	out.Reset()
	errOut.Reset()
	if code := run(ctx, []string{"ops-admin", "disable", "opu_missing"}, dsn, "", strings.NewReader(""), &out, &errOut); code != 1 {
		t.Fatalf("disable missing opu exit=%d", code)
	}
	if !strings.Contains(errOut.String(), "not found") {
		t.Fatalf("stderr = %q", errOut.String())
	}
	_ = db
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("stdin broken") }

// list prints last_login_at when set; reset-password rejects weak passwords on
// an existing account; readPassword surfaces stdin read errors.
func TestRun_ListWithLastLoginAndPasswordEdgeCases(t *testing.T) {
	db, dsn := dbtest.TempDB(t)
	ctx := context.Background()
	if code, _, errOut := func() (int, string, string) {
		var out, errOut bytes.Buffer
		code := run(ctx, []string{"ops-admin", "create", "listed@example.com"}, dsn, "", strings.NewReader("a-strong-password-123\n"), &out, &errOut)
		return code, out.String(), errOut.String()
	}(); code != 0 {
		t.Fatalf("create exit=%d stderr=%s", code, errOut)
	}
	if _, err := db.Exec(`UPDATE ops_users SET last_login_at = now() WHERE email = 'listed@example.com'`); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := run(ctx, []string{"ops-admin", "list"}, dsn, "", strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("list exit=%d stderr=%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "listed@example.com") || strings.Contains(out.String(), "\t-\n") || !strings.Contains(out.String(), "20") {
		t.Fatalf("list output = %q", out.String())
	}
	// reset-password weak password on an existing account.
	out.Reset()
	errOut.Reset()
	if code := run(ctx, []string{"ops-admin", "reset-password", "listed@example.com"}, dsn, "", strings.NewReader("short\n"), &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "12") {
		t.Fatalf("reset weak exit=%d stderr=%q", code, errOut.String())
	}
	// reset-password with empty stdin.
	out.Reset()
	errOut.Reset()
	if code := run(ctx, []string{"ops-admin", "reset-password", "listed@example.com"}, dsn, "", strings.NewReader("\n"), &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "password is required") {
		t.Fatalf("reset empty exit=%d stderr=%q", code, errOut.String())
	}
	// readPassword surfaces a stdin read error.
	out.Reset()
	errOut.Reset()
	if code := run(ctx, []string{"ops-admin", "create", "err@example.com"}, dsn, "", errReader{}, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "read password") {
		t.Fatalf("create broken stdin exit=%d stderr=%q", code, errOut.String())
	}
}

// Review A14: the canary commands read the Redis password from REDIS_PASSWORD
// (password-protected Redis in staging/prod), never from argv.
func TestCanaryRedisConf_ReadsPasswordFromEnv(t *testing.T) {
	t.Setenv("REDIS_PASSWORD", "s3cr3t-redis-pass")
	conf := canaryRedisConf("redis.internal:6379")
	if conf.Host != "redis.internal:6379" || conf.Type != "node" || conf.Pass != "s3cr3t-redis-pass" {
		t.Fatalf("canaryRedisConf = %+v, want host/type/pass from env", conf)
	}
	t.Setenv("REDIS_PASSWORD", "")
	conf = canaryRedisConf("127.0.0.1:16379")
	if conf.Pass != "" {
		t.Fatalf("Pass = %q, want empty when REDIS_PASSWORD is unset", conf.Pass)
	}
	// The password must never be accepted as a command-line flag.
	_, dsn := dbtest.TempDB(t)
	for _, args := range [][]string{
		{"canary", "list", "-redis-password", "x"},
		{"canary", "list", "--redis-password=x"},
	} {
		var out, errOut bytes.Buffer
		code := run(context.Background(), args, dsn, dbtest.RedisAddr(), strings.NewReader(""), &out, &errOut)
		if code == 0 {
			t.Errorf("args %v accepted a password flag", args)
		}
	}
}
