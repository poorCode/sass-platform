// Command opsctl is the internal ops CLI (docs/architecture/ops-console.md
// §3.2, docs/operations/audit-and-privacy.md §8, T-OPS-11, T-AUD-14):
//
//	opsctl ops-admin create <email>          create an ops admin (password via
//	                                         stdin or OPSCTL_PASSWORD; never args)
//	opsctl ops-admin list                    list ops admins
//	opsctl ops-admin disable <email|opu_id>  disable + revoke all ops sessions
//	opsctl ops-admin enable <email|opu_id>   re-enable
//	opsctl ops-admin reset-password <email|opu_id>
//	                                         set a new password + revoke sessions
//	opsctl canary add <project_id>           add a project to Redis Set canary:projects
//	opsctl canary remove <project_id>        remove a project from the canary set
//	opsctl canary list                       list the canary projects
//
// It connects directly to PostgreSQL (DATABASE_URL / TEST_DATABASE_URL or
// -dsn) and to Redis with the shared REDIS_ADDR / REDIS_PASSWORD env (the
// password is never accepted as a command-line argument). Account
// actions write ops_audit_events (actor=system, action=ops_admin.*,
// target_type=ops_user, masked email + status only, no ip/user_agent) in the
// same transaction as the change. It does NOT run migrations, seed the
// catalog, or touch tenant data (ops-console §3.2).
package main

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" database/sql driver
	"github.com/poorCode/sass-platform/backend/internal/audit"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/password"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// CanarySetKey is the Redis Set of project IDs routed to gateway-canary
// (docs/operations/deployment.md §6.2).
const CanarySetKey = "canary:projects"

// PasswordEnv is the environment variable carrying the ops password for
// non-interactive use (tests, automation). The password is never accepted as
// a command-line argument.
const PasswordEnv = "OPSCTL_PASSWORD"

func main() {
	dsn, redisAddr, args := extractGlobalFlags(os.Args[1:])
	os.Exit(run(context.Background(), args, dsn, redisAddr, os.Stdin, os.Stdout, os.Stderr))
}

// extractGlobalFlags pulls the global -dsn and -redis flags out of args.
func extractGlobalFlags(args []string) (dsn, redisAddr string, rest []string) {
	rest = make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "-dsn" || args[i] == "--dsn":
			if i+1 < len(args) {
				i++
				dsn = args[i]
			}
		case strings.HasPrefix(args[i], "-dsn="):
			dsn = strings.TrimPrefix(args[i], "-dsn=")
		case strings.HasPrefix(args[i], "--dsn="):
			dsn = strings.TrimPrefix(args[i], "--dsn=")
		case args[i] == "-redis" || args[i] == "--redis":
			if i+1 < len(args) {
				i++
				redisAddr = args[i]
			}
		case strings.HasPrefix(args[i], "-redis="):
			redisAddr = strings.TrimPrefix(args[i], "-redis=")
		case strings.HasPrefix(args[i], "--redis="):
			redisAddr = strings.TrimPrefix(args[i], "--redis=")
		default:
			rest = append(rest, args[i])
		}
	}
	return dsn, redisAddr, rest
}

func databaseURL(dsn string) string {
	if dsn != "" {
		return dsn
	}
	if v := os.Getenv("DATABASE_URL"); v != "" {
		return v
	}
	return os.Getenv("TEST_DATABASE_URL")
}

func redisAddrOrFlag(addr string) string {
	if addr != "" {
		return addr
	}
	if v := os.Getenv("REDIS_ADDR"); v != "" {
		return v
	}
	return os.Getenv("TEST_REDIS_ADDR")
}

// run executes the CLI command and returns the process exit code.
func run(ctx context.Context, args []string, dsn, redisAddr string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stderr)
		return 2
	}
	// The ops password must never be read from command-line arguments (T-OPS-11):
	// reject any explicit password flag and require stdin or OPSCTL_PASSWORD.
	for _, a := range args {
		if a == "-password" || a == "--password" || strings.HasPrefix(a, "-password=") || strings.HasPrefix(a, "--password=") {
			fmt.Fprintln(stderr, "opsctl: password must not be passed as a command-line argument; pipe it on stdin or set OPSCTL_PASSWORD")
			return 2
		}
	}
	group := args[0]
	rest := args[1:]
	switch group {
	case "ops-admin":
		return runOpsAdmin(ctx, rest, databaseURL(dsn), stdin, stdout, stderr)
	case "canary":
		return runCanary(ctx, rest, redisAddrOrFlag(redisAddr), stdout, stderr)
	case "-h", "--help", "help":
		printUsage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "opsctl: unknown command %q\n", group)
		printUsage(stderr)
		return 2
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "usage: opsctl <ops-admin|canary> <subcommand> [args] [-dsn URL] [-redis ADDR]")
	fmt.Fprintln(w, "  ops-admin create <email> | list | disable <email|opu_id> | enable <email|opu_id> | reset-password <email|opu_id>")
	fmt.Fprintln(w, "  canary add <project_id> | remove <project_id> | list")
}

func openDB(ctx context.Context, dsn string) (*sql.DB, error) {
	if dsn == "" {
		return nil, errors.New("DATABASE_URL is not set (pass -dsn or set DATABASE_URL / TEST_DATABASE_URL)")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("connect to database: %w", err)
	}
	return db, nil
}

// ---------------------------------------------------------------------------
// ops-admin subcommands
// ---------------------------------------------------------------------------

func runOpsAdmin(ctx context.Context, args []string, dsn string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "opsctl ops-admin: missing subcommand (create|list|disable|enable|reset-password)")
		return 2
	}
	sub := args[0]
	rest := args[1:]

	db, err := openDB(ctx, dsn)
	if err != nil {
		fmt.Fprintf(stderr, "opsctl ops-admin %s: %v\n", sub, err)
		return 1
	}
	defer db.Close()

	switch sub {
	case "list":
		if len(rest) != 0 {
			fmt.Fprintln(stderr, "opsctl ops-admin list: takes no arguments")
			return 2
		}
		return adminList(ctx, db, stdout, stderr)
	case "create", "disable", "enable", "reset-password":
		if len(rest) != 1 {
			fmt.Fprintf(stderr, "opsctl ops-admin %s: expected exactly one argument (email or ops user id)\n", sub)
			return 2
		}
		svc := &adminService{db: db, audit: audit.NewWriter(db), now: time.Now}
		switch sub {
		case "create":
			return adminCreate(ctx, svc, rest[0], stdin, stdout, stderr)
		case "disable":
			return adminSetStatus(ctx, svc, rest[0], "disabled", "ops_admin.disabled", stdout, stderr)
		case "enable":
			return adminSetStatus(ctx, svc, rest[0], "active", "ops_admin.enabled", stdout, stderr)
		case "reset-password":
			return adminResetPassword(ctx, svc, rest[0], stdin, stdout, stderr)
		}
	}
	fmt.Fprintf(stderr, "opsctl ops-admin: unknown subcommand %q\n", sub)
	return 2
}

type adminService struct {
	db    *sql.DB
	audit *audit.Writer
	now   func() time.Time
}

func normalizeEmailArg(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// findOpsUser resolves an email or opu_ id to (id, email, status).
func (s *adminService) findOpsUser(ctx context.Context, q queryRower, ref string) (id, email, status string, err error) {
	ref = strings.TrimSpace(ref)
	if strings.HasPrefix(ref, "opu_") {
		err = q.QueryRowContext(ctx, `SELECT ops_user_id, email, status FROM ops_users WHERE ops_user_id = $1`, ref).Scan(&id, &email, &status)
	} else {
		err = q.QueryRowContext(ctx, `SELECT ops_user_id, email, status FROM ops_users WHERE email = $1`, normalizeEmailArg(ref)).Scan(&id, &email, &status)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", "", fmt.Errorf("ops user %q not found", ref)
	}
	return id, email, status, err
}

type queryRower interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// readPassword reads the password from OPSCTL_PASSWORD or stdin (one line).
// The password is never read from command-line arguments.
func readPassword(stdin io.Reader, stderr io.Writer) (string, error) {
	if v := os.Getenv(PasswordEnv); v != "" {
		return v, nil
	}
	fmt.Fprint(stderr, "Password: ")
	r := bufio.NewReader(stdin)
	line, err := r.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read password: %w", err)
	}
	pw := strings.TrimRight(line, "\r\n")
	if pw == "" {
		return "", errors.New("password is required (pipe it on stdin or set OPSCTL_PASSWORD)")
	}
	return pw, nil
}

func adminCreate(ctx context.Context, svc *adminService, emailArg string, stdin io.Reader, stdout, stderr io.Writer) int {
	email := normalizeEmailArg(emailArg)
	if email == "" || !strings.Contains(email, "@") {
		fmt.Fprintf(stderr, "opsctl ops-admin create: invalid email %q\n", emailArg)
		return 2
	}
	pw, err := readPassword(stdin, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "opsctl ops-admin create: %v\n", err)
		return 1
	}
	if err := password.ValidatePolicy(pw, email); err != nil {
		fmt.Fprintf(stderr, "opsctl ops-admin create: %v\n", err)
		return 1
	}
	hash, err := password.Hash(pw)
	if err != nil {
		fmt.Fprintf(stderr, "opsctl ops-admin create: %v\n", err)
		return 1
	}

	now := svc.now().UTC()
	id := ids.Real("opu_")
	tx, err := svc.db.BeginTx(ctx, nil)
	if err != nil {
		fmt.Fprintf(stderr, "opsctl ops-admin create: %v\n", err)
		return 1
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO ops_users (ops_user_id, email, password_hash, status, created_at, updated_at)
		VALUES ($1, $2, $3, 'active', $4, $4)`, id, email, hash, now); err != nil {
		fmt.Fprintf(stderr, "opsctl ops-admin create: %v\n", err)
		return 1
	}
	if err := svc.audit.WriteOpsTx(ctx, tx, audit.Event{
		Actor: "system", Action: "ops_admin.created", TargetType: "ops_user", TargetID: id,
		After:     map[string]any{"email": email, "status": "active"},
		CreatedAt: now,
	}); err != nil {
		fmt.Fprintf(stderr, "opsctl ops-admin create: %v\n", err)
		return 1
	}
	if err := tx.Commit(); err != nil {
		fmt.Fprintf(stderr, "opsctl ops-admin create: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "created ops admin %s (%s)\n", id, email)
	return 0
}

func adminList(ctx context.Context, db *sql.DB, stdout, stderr io.Writer) int {
	rows, err := db.QueryContext(ctx, `SELECT ops_user_id, email, status, created_at, last_login_at FROM ops_users ORDER BY created_at ASC, ops_user_id ASC`)
	if err != nil {
		fmt.Fprintf(stderr, "opsctl ops-admin list: %v\n", err)
		return 1
	}
	defer rows.Close()
	fmt.Fprintln(stdout, "OPS_USER_ID\tEMAIL\tSTATUS\tCREATED_AT\tLAST_LOGIN_AT")
	for rows.Next() {
		var id, email, status string
		var created time.Time
		var last sql.NullTime
		if err := rows.Scan(&id, &email, &status, &created, &last); err != nil {
			fmt.Fprintf(stderr, "opsctl ops-admin list: %v\n", err)
			return 1
		}
		lastStr := "-"
		if last.Valid {
			lastStr = last.Time.UTC().Format(time.RFC3339)
		}
		fmt.Fprintf(stdout, "%s\t%s\t%s\t%s\t%s\n", id, email, status, created.UTC().Format(time.RFC3339), lastStr)
	}
	if err := rows.Err(); err != nil {
		fmt.Fprintf(stderr, "opsctl ops-admin list: %v\n", err)
		return 1
	}
	return 0
}

func adminSetStatus(ctx context.Context, svc *adminService, ref, target, action string, stdout, stderr io.Writer) int {
	now := svc.now().UTC()
	tx, err := svc.db.BeginTx(ctx, nil)
	if err != nil {
		fmt.Fprintf(stderr, "opsctl ops-admin %s: %v\n", action, err)
		return 1
	}
	defer func() { _ = tx.Rollback() }()

	id, email, current, err := svc.findOpsUser(ctx, tx, ref)
	if err != nil {
		fmt.Fprintf(stderr, "opsctl ops-admin: %v\n", err)
		return 1
	}
	if _, err := tx.ExecContext(ctx, `UPDATE ops_users SET status = $1, updated_at = $2 WHERE ops_user_id = $3`, target, now, id); err != nil {
		fmt.Fprintf(stderr, "opsctl ops-admin: %v\n", err)
		return 1
	}
	if target == "disabled" {
		// Disabling revokes every active ops session immediately (T-OPS-11).
		if _, err := tx.ExecContext(ctx, `UPDATE ops_sessions SET revoked_at = $1 WHERE ops_user_id = $2 AND revoked_at IS NULL`, now, id); err != nil {
			fmt.Fprintf(stderr, "opsctl ops-admin: revoke sessions: %v\n", err)
			return 1
		}
	}
	if err := svc.audit.WriteOpsTx(ctx, tx, audit.Event{
		Actor: "system", Action: action, TargetType: "ops_user", TargetID: id,
		Before:    map[string]any{"email": email, "status": current},
		After:     map[string]any{"email": email, "status": target},
		CreatedAt: now,
	}); err != nil {
		fmt.Fprintf(stderr, "opsctl ops-admin: %v\n", err)
		return 1
	}
	if err := tx.Commit(); err != nil {
		fmt.Fprintf(stderr, "opsctl ops-admin: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "%s: %s (%s)\n", action, id, target)
	return 0
}

func adminResetPassword(ctx context.Context, svc *adminService, ref string, stdin io.Reader, stdout, stderr io.Writer) int {
	now := svc.now().UTC()
	tx, err := svc.db.BeginTx(ctx, nil)
	if err != nil {
		fmt.Fprintf(stderr, "opsctl ops-admin reset-password: %v\n", err)
		return 1
	}
	defer func() { _ = tx.Rollback() }()
	id, email, status, err := svc.findOpsUser(ctx, tx, ref)
	if err != nil {
		fmt.Fprintf(stderr, "opsctl ops-admin: %v\n", err)
		return 1
	}
	pw, err := readPassword(stdin, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "opsctl ops-admin reset-password: %v\n", err)
		return 1
	}
	if err := password.ValidatePolicy(pw, email); err != nil {
		fmt.Fprintf(stderr, "opsctl ops-admin reset-password: %v\n", err)
		return 1
	}
	hash, err := password.Hash(pw)
	if err != nil {
		fmt.Fprintf(stderr, "opsctl ops-admin reset-password: %v\n", err)
		return 1
	}
	if _, err := tx.ExecContext(ctx, `UPDATE ops_users SET password_hash = $1, updated_at = $2 WHERE ops_user_id = $3`, hash, now, id); err != nil {
		fmt.Fprintf(stderr, "opsctl ops-admin reset-password: %v\n", err)
		return 1
	}
	if _, err := tx.ExecContext(ctx, `UPDATE ops_sessions SET revoked_at = $1 WHERE ops_user_id = $2 AND revoked_at IS NULL`, now, id); err != nil {
		fmt.Fprintf(stderr, "opsctl ops-admin reset-password: revoke sessions: %v\n", err)
		return 1
	}
	if err := svc.audit.WriteOpsTx(ctx, tx, audit.Event{
		Actor: "system", Action: "ops_admin.password_reset", TargetType: "ops_user", TargetID: id,
		After:     map[string]any{"email": email, "status": status},
		CreatedAt: now,
	}); err != nil {
		fmt.Fprintf(stderr, "opsctl ops-admin reset-password: %v\n", err)
		return 1
	}
	if err := tx.Commit(); err != nil {
		fmt.Fprintf(stderr, "opsctl ops-admin reset-password: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "ops_admin.password_reset: %s (all ops sessions revoked)\n", id)
	return 0
}

// canaryRedisConf builds the go-zero Redis config for the canary commands.
// The password comes from the REDIS_PASSWORD env only (never from argv, so it
// cannot leak via process listings or shell history); unset/empty works with
// Redis instances that have no auth.
func canaryRedisConf(addr string) redis.RedisConf {
	return redis.RedisConf{Host: addr, Pass: os.Getenv("REDIS_PASSWORD"), Type: "node"}
}

// ---------------------------------------------------------------------------
// canary subcommands (Redis Set canary:projects)
// ---------------------------------------------------------------------------

func runCanary(ctx context.Context, args []string, redisAddr string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "opsctl canary: missing subcommand (add|remove|list)")
		return 2
	}
	sub := args[0]
	rest := args[1:]
	if redisAddr == "" {
		fmt.Fprintln(stderr, "opsctl canary: REDIS_ADDR is not set (pass -redis or set REDIS_ADDR / TEST_REDIS_ADDR)")
		return 1
	}
	rds := redis.MustNewRedis(canaryRedisConf(redisAddr))
	switch sub {
	case "list":
		if len(rest) != 0 {
			fmt.Fprintln(stderr, "opsctl canary list: takes no arguments")
			return 2
		}
		members, err := rds.SmembersCtx(ctx, CanarySetKey)
		if err != nil {
			fmt.Fprintf(stderr, "opsctl canary list: %v\n", err)
			return 1
		}
		sort.Strings(members)
		for _, m := range members {
			fmt.Fprintln(stdout, m)
		}
		return 0
	case "add", "remove":
		if len(rest) != 1 || strings.TrimSpace(rest[0]) == "" {
			fmt.Fprintf(stderr, "opsctl canary %s: expected exactly one project_id\n", sub)
			return 2
		}
		projectID := strings.TrimSpace(rest[0])
		if sub == "add" {
			if _, err := rds.SaddCtx(ctx, CanarySetKey, projectID); err != nil {
				fmt.Fprintf(stderr, "opsctl canary add: %v\n", err)
				return 1
			}
		} else {
			if _, err := rds.SremCtx(ctx, CanarySetKey, projectID); err != nil {
				fmt.Fprintf(stderr, "opsctl canary remove: %v\n", err)
				return 1
			}
		}
		fmt.Fprintf(stdout, "canary %s: %s\n", sub, projectID)
		return 0
	}
	fmt.Fprintf(stderr, "opsctl canary: unknown subcommand %q\n", sub)
	return 2
}
