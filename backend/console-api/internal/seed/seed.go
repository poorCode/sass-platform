// Package seed writes deterministic E2E fixtures for the web console tests
// (docs/operations/testing-strategy.md §6). It is only invoked through the
// explicit, test-only `console-api seed` subcommand — never from the server's
// default behaviour — and is idempotent for a given run suffix.
//
// The fixtures cover an Organization + Owner (plus a second Organization and a
// Viewer member), an active and an archived Project, an API Key, call records
// and usage events/aggregates for the current month, and invitations in the
// pending / expired / revoked states (including one for an existing account).
package seed

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" database/sql driver
	"github.com/poorCode/sass-platform/backend/internal/catalog"
	"github.com/poorCode/sass-platform/backend/internal/password"
	"github.com/poorCode/sass-platform/backend/internal/token"
	"github.com/poorCode/sass-platform/backend/migrations"
)

// DefaultPassword is the password for the seeded owner and viewer accounts.
// It satisfies the password policy for the seeded email addresses.
const DefaultPassword = "E2E-Correct-Horse-Battery-42"

// Options configures one seed run.
type Options struct {
	// DatabaseURL is the PostgreSQL DSN. The database is created when missing
	// and migrated before seeding.
	DatabaseURL string
	// Suffix makes resource names/IDs unique per run (lowercase letters,
	// digits, '-', '_'). Empty generates a random 12-character hex suffix.
	Suffix string
	// Password is the password for the seeded accounts (default DefaultPassword).
	Password string
	// SiteOrigin is used to build invite links (default: relative /invite/<token>).
	SiteOrigin string
	// OutPath optionally writes the Result JSON to this file.
	OutPath string
	// CatalogPath optionally points at a catalog YAML file (configs/models.yaml);
	// when empty the usual repository locations are probed.
	CatalogPath string
	// Now overrides the clock (tests); zero uses time.Now().UTC().
	Now time.Time
}

// Identity is a seeded user account.
type Identity struct {
	ID       string `json:"id"`
	Email    string `json:"email"`
	Password string `json:"password"`
	Role     string `json:"role"`
}

// ProjectResult is a seeded project.
type ProjectResult struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

// APIKeyResult is a seeded API key (plaintext is deterministic for the suffix).
type APIKeyResult struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Plaintext string `json:"plaintext"`
	Last4     string `json:"last4"`
}

// InvitationResult is a seeded invitation token (plaintext is shown here only).
type InvitationResult struct {
	ID     string `json:"id"`
	Token  string `json:"token"`
	Link   string `json:"link"`
	Email  string `json:"email"`
	Role   string `json:"role"`
	Status string `json:"status"`
}

// InvitationsResult groups the seeded invitation states.
type InvitationsResult struct {
	NewAccount      InvitationResult `json:"new_account"`
	ExistingAccount InvitationResult `json:"existing_account"`
	Expired         InvitationResult `json:"expired"`
	Revoked         InvitationResult `json:"revoked"`
}

// Result is the seed output consumed by the E2E harness.
type Result struct {
	Suffix          string            `json:"suffix"`
	OrgID           string            `json:"org_id"`
	OrgName         string            `json:"org_name"`
	OtherOrgID      string            `json:"other_org_id"`
	OtherOrgName    string            `json:"other_org_name"`
	Owner           Identity          `json:"owner"`
	Viewer          Identity          `json:"viewer"`
	Project         ProjectResult     `json:"project"`
	ArchivedProject ProjectResult     `json:"archived_project"`
	APIKey          APIKeyResult      `json:"api_key"`
	Invitations     InvitationsResult `json:"invitations"`
	// RequestIDs are the seeded call record request IDs (for deep-link tests).
	RequestIDs []string `json:"request_ids"`
}

var (
	suffixRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
	identRe     = regexp.MustCompile(`^[a-z0-9_]+$`)
	base62Chars = []byte("0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz")
)

// Run creates the database when missing, applies migrations, writes the
// deterministic fixtures for opts.Suffix and returns (and optionally writes)
// the Result. Re-running with the same suffix leaves the fixtures unchanged.
func Run(ctx context.Context, opts Options) (*Result, error) {
	if opts.DatabaseURL == "" {
		return nil, errors.New("seed: database URL is required")
	}
	if opts.Password == "" {
		opts.Password = DefaultPassword
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	suffix := opts.Suffix
	if suffix == "" {
		b := make([]byte, 6)
		if _, err := rand.Read(b); err != nil {
			return nil, fmt.Errorf("seed: generate suffix: %w", err)
		}
		suffix = hex.EncodeToString(b)
	}
	if !suffixRe.MatchString(suffix) {
		return nil, fmt.Errorf("seed: invalid suffix %q (use lowercase letters, digits, '-' or '_')", suffix)
	}
	if _, err := EnsureDatabase(ctx, opts.DatabaseURL); err != nil {
		return nil, err
	}
	if err := migrations.Up(opts.DatabaseURL); err != nil {
		return nil, fmt.Errorf("seed: migrate: %w", err)
	}
	db, err := sql.Open("pgx", opts.DatabaseURL)
	if err != nil {
		return nil, fmt.Errorf("seed: open database: %w", err)
	}
	defer db.Close()
	if err := db.PingContext(ctx); err != nil {
		return nil, fmt.Errorf("seed: connect to database: %w", err)
	}

	res := buildResult(suffix, opts.Password)

	gptID, claudeID, err := seedCatalog(ctx, db, opts.CatalogPath, suffix)
	if err != nil {
		return nil, err
	}
	res.APIKey = APIKeyResult{
		ID:        "key_e2e_" + suffix + "_main",
		Name:      "E2E 主 Key",
		Plaintext: deterministicAPIKey("api-key-" + suffix),
	}
	res.APIKey.Last4 = res.APIKey.Plaintext[len(res.APIKey.Plaintext)-4:]

	if err := seedRows(ctx, db, res, opts, now, gptID, claudeID); err != nil {
		return nil, err
	}

	out, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("seed: encode result: %w", err)
	}
	if opts.OutPath != "" {
		if err := os.MkdirAll(filepath.Dir(opts.OutPath), 0o750); err != nil {
			return nil, fmt.Errorf("seed: create output directory: %w", err)
		}
		if err := os.WriteFile(opts.OutPath, append(out, '\n'), 0o600); err != nil {
			return nil, fmt.Errorf("seed: write output: %w", err)
		}
	}
	return res, nil
}

func buildResult(suffix, pw string) *Result {
	return &Result{
		Suffix:          suffix,
		OrgID:           "org_e2e_" + suffix,
		OrgName:         "E2E 组织 " + suffix,
		OtherOrgID:      "org_e2e_" + suffix + "_two",
		OtherOrgName:    "E2E 第二组织 " + suffix,
		Owner:           Identity{ID: "usr_e2e_" + suffix + "_owner", Email: "owner-" + suffix + "@example.com", Password: pw, Role: "owner"},
		Viewer:          Identity{ID: "usr_e2e_" + suffix + "_viewer", Email: "viewer-" + suffix + "@example.com", Password: pw, Role: "viewer"},
		Project:         ProjectResult{ID: "prj_e2e_" + suffix + "_main", Name: "E2E 主项目 " + suffix, Status: "active"},
		ArchivedProject: ProjectResult{ID: "prj_e2e_" + suffix + "_archived", Name: "E2E 归档项目 " + suffix, Status: "archived"},
		Invitations: InvitationsResult{
			NewAccount: InvitationResult{
				ID:     "inv_e2e_" + suffix + "_new",
				Token:  deterministicToken("invite-new-" + suffix),
				Email:  "invitee-" + suffix + "@example.com",
				Role:   "developer",
				Status: "pending",
			},
			ExistingAccount: InvitationResult{
				ID:     "inv_e2e_" + suffix + "_existing",
				Token:  deterministicToken("invite-existing-" + suffix),
				Email:  "owner-" + suffix + "@example.com",
				Role:   "admin",
				Status: "pending",
			},
			Expired: InvitationResult{
				ID:     "inv_e2e_" + suffix + "_expired",
				Token:  deterministicToken("invite-expired-" + suffix),
				Email:  "expired-" + suffix + "@example.com",
				Role:   "viewer",
				Status: "pending",
			},
			Revoked: InvitationResult{
				ID:     "inv_e2e_" + suffix + "_revoked",
				Token:  deterministicToken("invite-revoked-" + suffix),
				Email:  "revoked-" + suffix + "@example.com",
				Role:   "viewer",
				Status: "revoked",
			},
		},
		RequestIDs: []string{
			"req_e2e_" + suffix + "_c01",
			"req_e2e_" + suffix + "_c02",
			"req_e2e_" + suffix + "_c03",
			"req_e2e_" + suffix + "_c04",
			"req_e2e_" + suffix + "_c05",
			"req_e2e_" + suffix + "_c06",
		},
	}
}

// deterministicToken derives a 43-character base64url token from a label so a
// re-run with the same suffix reproduces the same invitation tokens.
func deterministicToken(label string) string {
	sum := sha256.Sum256([]byte("sass-platform-e2e:" + label))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// deterministicAPIKey derives an `sk-` + 43 base62 key from a label.
func deterministicAPIKey(label string) string {
	sum := sha256.Sum256([]byte("sass-platform-e2e:" + label))
	out := make([]byte, 43)
	for i := range out {
		out[i] = base62Chars[int(sum[i%len(sum)])%len(base62Chars)]
	}
	// Mix in a second hash pass so each position depends on more than one byte.
	sum2 := sha256.Sum256(sum[:])
	for i := range out {
		out[i] = base62Chars[(int(out[i])+int(sum2[i%len(sum2)]))%len(base62Chars)]
	}
	return "sk-" + string(out)
}

// EnsureDatabase creates the PostgreSQL database named in dsn when it does not
// exist yet and reports whether it was created. The database name must be a
// plain lowercase identifier.
func EnsureDatabase(ctx context.Context, dsn string) (bool, error) {
	u, err := url.Parse(dsn)
	if err != nil {
		return false, fmt.Errorf("seed: parse database URL: %w", err)
	}
	name := strings.TrimPrefix(u.Path, "/")
	if name == "" || !identRe.MatchString(name) {
		return false, fmt.Errorf("seed: database name %q must match [a-z0-9_]+", name)
	}
	adminURL := *u
	adminURL.Path = "/postgres"
	admin, err := sql.Open("pgx", adminURL.String())
	if err != nil {
		return false, fmt.Errorf("seed: open admin database: %w", err)
	}
	defer admin.Close()
	if err := admin.PingContext(ctx); err != nil {
		return false, fmt.Errorf("seed: connect to admin database: %w", err)
	}
	var exists bool
	if err := admin.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)`, name).Scan(&exists); err != nil {
		return false, fmt.Errorf("seed: check database: %w", err)
	}
	if exists {
		return false, nil
	}
	if _, err := admin.ExecContext(ctx, `CREATE DATABASE "`+name+`"`); err != nil {
		return false, fmt.Errorf("seed: create database %s: %w", name, err)
	}
	return true, nil
}

func seedCatalog(ctx context.Context, db *sql.DB, catalogPath, suffix string) (gptID, claudeID string, err error) {
	path := catalogPath
	if path == "" {
		path = resolveCatalogPath()
	}
	if path != "" {
		entries, lerr := catalog.LoadFile(path)
		if lerr != nil {
			return "", "", fmt.Errorf("seed: load catalog %s: %w", path, lerr)
		}
		if _, serr := catalog.Seed(ctx, db, entries); serr != nil {
			return "", "", fmt.Errorf("seed: seed catalog: %w", serr)
		}
	}
	lookup := func(name, fallback string) (string, error) {
		var id string
		err := db.QueryRowContext(ctx, `SELECT id FROM models WHERE model_name = $1`, name).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return fallback, nil
		}
		if err != nil {
			return "", err
		}
		return id, nil
	}
	if gptID, err = lookup("gpt-x", "mdl_e2e_"+suffix+"_gptx"); err != nil {
		return "", "", fmt.Errorf("seed: lookup model gpt-x: %w", err)
	}
	if claudeID, err = lookup("claude-x", "mdl_e2e_"+suffix+"_claudex"); err != nil {
		return "", "", fmt.Errorf("seed: lookup model claude-x: %w", err)
	}
	return gptID, claudeID, nil
}

func resolveCatalogPath() string {
	for _, p := range []string{
		"configs/models.yaml",
		"../configs/models.yaml",
		"../../configs/models.yaml",
		"../../../configs/models.yaml",
		"../../../../configs/models.yaml",
	} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

func seedRows(ctx context.Context, db *sql.DB, res *Result, opts Options, now time.Time, gptID, claudeID string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("seed: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	exec := func(q string, args ...any) error {
		if _, err := tx.ExecContext(ctx, q, args...); err != nil {
			return fmt.Errorf("seed: %s: %w", firstLine(q), err)
		}
		return nil
	}

	// Organizations, users and memberships.
	if err := exec(`INSERT INTO organizations (id, name, status) VALUES ($1, $2, 'active'), ($3, $4, 'active')
		ON CONFLICT (id) DO NOTHING`, res.OrgID, res.OrgName, res.OtherOrgID, res.OtherOrgName); err != nil {
		return err
	}
	for _, id := range []Identity{res.Owner, res.Viewer} {
		hash, herr := password.Hash(id.Password)
		if herr != nil {
			return fmt.Errorf("seed: hash password: %w", herr)
		}
		if err := exec(`INSERT INTO users (user_id, email, password_hash, status, email_verified_at)
			VALUES ($1, $2, $3, 'active', $4) ON CONFLICT (user_id) DO NOTHING`, id.ID, id.Email, hash, now); err != nil {
			return err
		}
	}
	if err := exec(`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES
		($1, $2, $3, 'owner', 'active'),
		($4, $2, $5, 'admin', 'active'),
		($6, $7, $3, 'viewer', 'active')
		ON CONFLICT (mem_id) DO NOTHING`,
		"mem_e2e_"+res.Suffix+"_owner", res.Owner.ID, res.OrgID,
		"mem_e2e_"+res.Suffix+"_owner_two", res.OtherOrgID,
		"mem_e2e_"+res.Suffix+"_viewer", res.Viewer.ID); err != nil {
		return err
	}

	// Projects: active main + archived.
	if err := exec(`INSERT INTO projects (id, org_id, name, status, archived_at) VALUES
		($1, $2, $3, 'active', NULL),
		($4, $2, $5, 'archived', $6)
		ON CONFLICT (id) DO NOTHING`,
		res.Project.ID, res.OrgID, res.Project.Name,
		res.ArchivedProject.ID, res.ArchivedProject.Name, now); err != nil {
		return err
	}
	// Quotas (defaults: RPM 600 / TPM 200000 / concurrency 50 / monthly 10M).
	if err := exec(`INSERT INTO quotas (org_id, project_id, rpm, tpm, concurrency, monthly_token_quota) VALUES
		($1, $2, 600, 200000, 50, 10000000),
		($1, $3, 600, 200000, 50, 10000000)
		ON CONFLICT (project_id) DO NOTHING`,
		res.OrgID, res.Project.ID, res.ArchivedProject.ID); err != nil {
		return err
	}

	// API key (active) on the main project.
	if err := exec(`INSERT INTO api_keys (key_id, org_id, project_id, name, key_hash, last4, status, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, 'active', $7) ON CONFLICT (key_id) DO NOTHING`,
		res.APIKey.ID, res.OrgID, res.Project.ID, res.APIKey.Name,
		token.HashSecret(res.APIKey.Plaintext), res.APIKey.Last4, res.Owner.ID); err != nil {
		return err
	}

	// Invitations.
	invite := func(inv *InvitationResult, invitedBy, status string, expires time.Time) error {
		if invitesErr := exec(`INSERT INTO invitations (inv_id, org_id, email, role, token_hash, invited_by, status, expires_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8) ON CONFLICT (inv_id) DO NOTHING`,
			inv.ID, res.OrgID, inv.Email, inv.Role, token.HashSecret(inv.Token), invitedBy, status, expires); invitesErr != nil {
			return invitesErr
		}
		inv.Status = status
		inv.Link = strings.TrimRight(opts.SiteOrigin, "/") + "/invite/" + inv.Token
		return nil
	}
	if err := invite(&res.Invitations.NewAccount, res.Owner.ID, "pending", now.Add(7*24*time.Hour)); err != nil {
		return err
	}
	if err := invite(&res.Invitations.ExistingAccount, res.Owner.ID, "pending", now.Add(7*24*time.Hour)); err != nil {
		return err
	}
	if err := invite(&res.Invitations.Expired, res.Owner.ID, "pending", now.Add(-24*time.Hour)); err != nil {
		return err
	}
	if err := invite(&res.Invitations.Revoked, res.Owner.ID, "revoked", now.Add(7*24*time.Hour)); err != nil {
		return err
	}

	// Fixed timestamps inside the current UTC month so re-runs keep the same
	// partition rows (idempotent) and stay inside provisioned partitions.
	base := time.Date(now.Year(), now.Month(), 1, 1, 0, 0, 0, time.UTC)
	if err := seedCallAndUsage(ctx, tx, res, base, gptID, claudeID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("seed: commit: %w", err)
	}
	return nil
}

type seededCall struct {
	n            int
	endpoint     string
	stream       bool
	model        string
	modelID      string
	status       int
	errorCode    *string
	errorMsg     *string
	latencyMs    int
	ttftMs       *int
	metered      bool
	usageNote    *string
	inputTokens  int
	outputTokens int
}

func strPtr(s string) *string { return &s }

func seedCallAndUsage(ctx context.Context, tx *sql.Tx, res *Result, base time.Time, gptID, claudeID string) error {
	t1 := int(120)
	t2 := int(340)
	calls := []seededCall{
		{1, "/v1/chat/completions", false, "gpt-x", gptID, 200, nil, nil, 420, &t1, true, nil, 1200, 350},
		{2, "/v1/chat/completions", true, "gpt-x", gptID, 200, nil, nil, 880, &t2, true, nil, 900, 640},
		{3, "/v1/chat/completions", false, "claude-x", claudeID, 200, nil, nil, 1500, nil, true, nil, 2100, 800},
		{4, "/v1/embeddings", false, "gpt-x", gptID, 200, nil, nil, 180, nil, true, nil, 400, 0},
		{5, "/v1/chat/completions", false, "gpt-x", gptID, 400, strPtr("invalid_request"), strPtr("The request is invalid."), 12, nil, false, nil, 0, 0},
		{6, "/v1/chat/completions", true, "claude-x", claudeID, 429, strPtr("rate_limit_exceeded"), strPtr("Rate limit exceeded: requests per minute limit is 600"), 5, nil, false, nil, 0, 0},
	}
	for i, c := range calls {
		requestID := res.RequestIDs[i]
		recordedAt := base.Add(time.Duration(c.n) * time.Minute)
		if _, err := tx.ExecContext(ctx, `INSERT INTO call_records
			(request_id, org_id, project_id, api_key_id, endpoint, stream, model, http_status, error_code, error_message, latency_ms, ttft_ms, metered, usage_note, recorded_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
			ON CONFLICT (request_id, recorded_at) DO NOTHING`,
			requestID, res.OrgID, res.Project.ID, res.APIKey.ID, c.endpoint, c.stream, c.model, c.status,
			c.errorCode, c.errorMsg, c.latencyMs, c.ttftMs, c.metered, c.usageNote, recordedAt); err != nil {
			return fmt.Errorf("seed: insert call record: %w", err)
		}
		if c.inputTokens == 0 && c.outputTokens == 0 {
			continue
		}
		total := c.inputTokens + c.outputTokens
		status := "success"
		if _, err := tx.ExecContext(ctx, `INSERT INTO usage_events
			(request_id, org_id, project_id, api_key_id, model_id, model_name, input_tokens, output_tokens, cache_read_tokens, total_tokens, estimated, status, event_time)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 0, $9, false, $10, $11)
			ON CONFLICT (request_id, event_time) DO NOTHING`,
			requestID, res.OrgID, res.Project.ID, res.APIKey.ID, c.modelID, c.model, c.inputTokens, c.outputTokens, total, status, recordedAt); err != nil {
			return fmt.Errorf("seed: insert usage event: %w", err)
		}
	}

	// Hour and day aggregates for the two models.
	aggregates := []struct {
		granularity string
		bucket      time.Time
		modelID     string
		requests    int64
		input       int64
		output      int64
		total       int64
	}{
		{"hour", base, gptID, 3, 2500, 990, 3490},
		{"hour", base, claudeID, 1, 2100, 800, 2900},
		{"day", base, gptID, 3, 2500, 990, 3490},
		{"day", base, claudeID, 1, 2100, 800, 2900},
	}
	for _, a := range aggregates {
		if _, err := tx.ExecContext(ctx, `INSERT INTO usage_aggregates
			(granularity, bucket_start, org_id, project_id, api_key_id, model_id, requests, input_tokens, output_tokens, cache_read_tokens, total_tokens, interrupted_requests, estimated_events)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 0, $10, 0, 0)
			ON CONFLICT (granularity, bucket_start, project_id, api_key_id, model_id) DO NOTHING`,
			a.granularity, a.bucket, res.OrgID, res.Project.ID, res.APIKey.ID, a.modelID,
			a.requests, a.input, a.output, a.total); err != nil {
			return fmt.Errorf("seed: insert usage aggregate: %w", err)
		}
	}
	return nil
}

func firstLine(q string) string {
	q = strings.TrimSpace(q)
	if i := strings.IndexByte(q, '\n'); i >= 0 {
		return q[:i]
	}
	return q
}
