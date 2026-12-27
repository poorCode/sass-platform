// Package seed writes deterministic E2E fixtures for the web console tests
// (docs/operations/testing-strategy.md §6). It is only invoked through the
// explicit, test-only `console-api seed` subcommand — never from the server's
// default behaviour — and is idempotent for a given run suffix.
//
// The fixtures cover an Organization + Owner (plus a second Organization and a
// Viewer member), an active and an archived Project, an API Key, call records
// and usage events/aggregates for the current month, and invitations in the
// pending (new and existing account) / expired / revoked / accepted states.
// Mutable flows (accepting an invitation, resetting a password) consume
// one-time tokens, so each flow carries one token per (viewport, retry) slot:
// Playwright runs every spec in two projects with up to two retries in CI.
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
	"net"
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

// DefaultPassword is the password for the seeded accounts. It satisfies the
// password policy for the seeded email addresses.
const DefaultPassword = "E2E-Correct-Horse-Battery-42"

// RotatedPassword is the new password used by the reset-password E2E flow; it
// is shared by both viewports so concurrent runs converge on the same value.
const RotatedPassword = "E2E-Rotated-Horse-Battery-42"

// TokenSlots is the number of one-time tokens seeded per mutable flow. Each
// consuming E2E test gets its own block of 6 slots: two Playwright projects
// (desktop + mobile) times (1 attempt + 2 CI retries). The reset and
// new-account flows have one consuming test each; the existing-account flow
// has three.
const TokenSlots = 18

// SlotsPerTest is the number of token slots reserved per consuming E2E test.
const SlotsPerTest = 6

// ConsoleSlots is the number of isolated console Organizations (indexed like
// token slots: testIndex*6 + project*3 + retry) covering the write-heavy and
// RBAC console E2E specs (13 test indices x 6 slots; test index 6 is reserved
// for the /personal Personal API Key flows, test index 7 for the /personal
// quota card flows, test index 8 for the /members personal quota flows, test
// index 9 for the /personal quota request flow, test index 10 for the
// /members quota request review flow, test index 11 for the /members quota
// request role visibility checks and test index 12 for the /personal usage &
// spend flows).
const ConsoleSlots = 78

// PersonalUsageSlotIndex is the console-org test index whose Viewer member
// carries a deterministic personal usage fixture for the /personal 用量与花费
// E2E flows (today's hour buckets + this UTC month's day aggregates/costs).
const PersonalUsageSlotIndex = 12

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
	// SiteOrigin is used to build invite/reset links (empty → relative links).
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

// OpsOrgResult is a seeded Organization used only by the (ops) E2E specs.
type OpsOrgResult struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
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
	// User is set for existing-account invitations: the account that must log
	// in before accepting.
	User *Identity `json:"user,omitempty"`
}

// InvitationsResult groups the seeded invitation states. NewAccount and
// ExistingAccount hold TokenSlots entries each (indexed by viewport*3+retry);
// Expired, Revoked and Accepted are read-only status fixtures.
type InvitationsResult struct {
	NewAccount      []InvitationResult `json:"new_account"`
	ExistingAccount []InvitationResult `json:"existing_account"`
	Expired         InvitationResult   `json:"expired"`
	Revoked         InvitationResult   `json:"revoked"`
	Accepted        InvitationResult   `json:"accepted"`
}

// ConsoleOrgResult is a per-(viewport, retry) isolated Organization for the
// write-heavy console E2E flows (/projects, /members): an Owner and a Viewer
// member, no projects and no invitations, so renaming the Organization,
// creating/removing members and leaving never races the shared tenant Org.
type ConsoleOrgResult struct {
	ID           string        `json:"id"`
	Name         string        `json:"name"`
	Owner        Identity      `json:"owner"`
	Member       Identity      `json:"member"`
	Project      ProjectResult `json:"project"`
	EmptyProject ProjectResult `json:"empty_project"`
	APIKey       APIKeyResult  `json:"api_key"`
	// FreshOrg/FreshOwner: an Organization with no projects, calls or
	// invitations for the console pages' empty states (/, /usage, /logs,
	// /projects, /members).
	FreshOrgID   string   `json:"fresh_org_id"`
	FreshOrgName string   `json:"fresh_org_name"`
	FreshOwner   Identity `json:"fresh_owner"`
	// Switcher is a member of this console org (admin) and of AltOrg (owner),
	// for the /members org-switcher E2E flow without touching the shared
	// switcher account used by sidebar.spec.ts.
	Switcher   Identity `json:"switcher"`
	AltOrgID   string   `json:"alt_org_id"`
	AltOrgName string   `json:"alt_org_name"`
}

// ResetTokensResult holds one-time password reset tokens for ResetUser (the
// /reset/[token] page fixtures). Valid holds TokenSlots tokens; Expired and
// Used are read-only status fixtures.
type ResetTokensResult struct {
	Valid       []string `json:"valid"`
	Expired     string   `json:"expired"`
	Used        string   `json:"used"`
	NewPassword string   `json:"new_password"`
}

// Result is the seed output consumed by the E2E harness.
type Result struct {
	Suffix       string   `json:"suffix"`
	SiteOrigin   string   `json:"site_origin"`
	OrgID        string   `json:"org_id"`
	OrgName      string   `json:"org_name"`
	OtherOrgID   string   `json:"other_org_id"`
	OtherOrgName string   `json:"other_org_name"`
	Owner        Identity `json:"owner"`
	Admin        Identity `json:"admin"`
	Developer    Identity `json:"developer"`
	Viewer       Identity `json:"viewer"`
	ResetUser    Identity `json:"reset_user"`
	// Switcher belongs to both Organizations (admin in the main org, developer
	// in the second) so the org-switcher E2E flow never changes the Owner's
	// default org for other specs.
	Switcher        Identity          `json:"switcher"`
	Project         ProjectResult     `json:"project"`
	SecondProject   ProjectResult     `json:"second_project"`
	ArchivedProject ProjectResult     `json:"archived_project"`
	APIKey          APIKeyResult      `json:"api_key"`
	Invitations     InvitationsResult `json:"invitations"`
	ResetTokens     ResetTokensResult `json:"reset_tokens"`
	// OpsAdmin is the seeded ops backoffice account (an ops_users row) for the
	// (ops) E2E flows (IMP-16); password follows the same policy as accounts.
	OpsAdmin Identity `json:"ops_admin"`
	// OpsUsers are per-(viewport, retry) tenant Users targeted by the ops
	// disable/enable and password-reset-link specs so concurrent runs never
	// fight over one account's state.
	OpsUsers []Identity `json:"ops_users"`
	// OpsOrgs/OpsProjects are per-(viewport, retry) Organizations and their
	// single active Project (with a quota row) for the ops suspend/resume and
	// quota-edit specs, isolated from the tenant Org/Owner used by other specs.
	OpsOrgs     []OpsOrgResult  `json:"ops_orgs"`
	OpsProjects []ProjectResult `json:"ops_projects"`
	// LoginLockEmail is a dedicated (non-existent) address for the login 429
	// countdown spec so failed-attempt counting never locks a real seeded user.
	LoginLockEmail string `json:"login_lock_email"`
	// RequestIDs are the seeded call record request IDs (month-start fixture).
	RequestIDs      []string `json:"request_ids"`
	ErrorRequestIDs []string `json:"error_request_ids"`
	// DisabledKey/RevokedKey are extra API keys on the main project so the
	// /keys status filter and status chips have fixtures for every state.
	DisabledKey *APIKeyResult `json:"disabled_key,omitempty"`
	RevokedKey  *APIKeyResult `json:"revoked_key,omitempty"`
	// ConsoleOrgs are per-(viewport, retry) isolated Organizations (Owner +
	// Viewer member, no projects) for the write-heavy console E2E flows.
	ConsoleOrgs []ConsoleOrgResult `json:"console_orgs"`
	// RecentRequestIDs are call records inside the last 24h (newest first).
	RecentRequestIDs []string `json:"recent_request_ids"`
	// RecentErrorRequestIDs are the error call records among the recent ones.
	RecentErrorRequestIDs []string `json:"recent_error_request_ids"`
	// DetailRequestID is a metered 200 call with a token snapshot, TTFT and a
	// matching success UsageEvent (for the /logs detail drawer).
	DetailRequestID string `json:"detail_request_id"`
	// EstimatedRequestID is a metered 502 upstream_error call with
	// usage_note=usage_missing_interrupted, an estimated token snapshot, an
	// upstream_error summary and an interrupted UsageEvent.
	EstimatedRequestID string `json:"estimated_request_id"`
	// ErrorDetailRequestID is an unmetered 400 preflight rejection with
	// usage_note=preflight_rejected and no UsageEvent.
	ErrorDetailRequestID string `json:"error_detail_request_id"`
	// UnknownRequestID is not stored anywhere (unknown ?request_id= empty state).
	UnknownRequestID string `json:"unknown_request_id"`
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
	if err := CheckEnvironment(opts.DatabaseURL, os.Getenv); err != nil {
		return nil, err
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

	res := buildResult(suffix, opts.Password, opts.SiteOrigin)

	gptID, claudeID, err := seedCatalog(ctx, db, opts.CatalogPath)
	if err != nil {
		return nil, err
	}
	res.APIKey = APIKeyResult{
		ID:        "key_e2e_" + suffix + "_main",
		Name:      "E2E 主 Key",
		Plaintext: deterministicAPIKey("api-key-" + suffix),
	}
	res.APIKey.Last4 = res.APIKey.Plaintext[len(res.APIKey.Plaintext)-4:]

	if err := seedRows(ctx, db, res, now, gptID, claudeID); err != nil {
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

func buildResult(suffix, pw, siteOrigin string) *Result {
	base := strings.TrimRight(siteOrigin, "/")
	inviteLink := func(tok string) string { return base + "/invite/" + tok }
	resetLink := func(tok string) string { return base + "/reset/" + tok }

	res := &Result{
		Suffix:          suffix,
		SiteOrigin:      siteOrigin,
		OrgID:           "org_e2e_" + suffix,
		OrgName:         "E2E 组织 " + suffix,
		OtherOrgID:      "org_e2e_" + suffix + "_two",
		OtherOrgName:    "E2E 第二组织 " + suffix,
		Owner:           Identity{ID: "usr_e2e_" + suffix + "_owner", Email: "owner-" + suffix + "@example.com", Password: pw, Role: "owner"},
		Admin:           Identity{ID: "usr_e2e_" + suffix + "_admin", Email: "admin-" + suffix + "@example.com", Password: pw, Role: "admin"},
		Developer:       Identity{ID: "usr_e2e_" + suffix + "_developer", Email: "developer-" + suffix + "@example.com", Password: pw, Role: "developer"},
		Viewer:          Identity{ID: "usr_e2e_" + suffix + "_viewer", Email: "viewer-" + suffix + "@example.com", Password: pw, Role: "viewer"},
		ResetUser:       Identity{ID: "usr_e2e_" + suffix + "_reset", Email: "reset-" + suffix + "@example.com", Password: pw, Role: "developer"},
		Switcher:        Identity{ID: "usr_e2e_" + suffix + "_switcher", Email: "switcher-" + suffix + "@example.com", Password: pw, Role: "admin"},
		OpsAdmin:        Identity{ID: "opu_e2e_" + suffix + "_admin", Email: "ops-admin-" + suffix + "@example.com", Password: pw, Role: "ops_admin"},
		Project:         ProjectResult{ID: "prj_e2e_" + suffix + "_main", Name: "E2E 主项目 " + suffix, Status: "active"},
		SecondProject:   ProjectResult{ID: "prj_e2e_" + suffix + "_second", Name: "E2E 第二项目 " + suffix, Status: "active"},
		ArchivedProject: ProjectResult{ID: "prj_e2e_" + suffix + "_archived", Name: "E2E 归档项目 " + suffix, Status: "archived"},
		LoginLockEmail:  "lock-" + suffix + "@example.com",
		RequestIDs: []string{
			"req_e2e_" + suffix + "_c01",
			"req_e2e_" + suffix + "_c02",
			"req_e2e_" + suffix + "_c03",
			"req_e2e_" + suffix + "_c04",
			"req_e2e_" + suffix + "_c05",
			"req_e2e_" + suffix + "_c06",
		},
		ErrorRequestIDs: []string{
			"req_e2e_" + suffix + "_c05",
			"req_e2e_" + suffix + "_c06",
		},
		ResetTokens: ResetTokensResult{
			Expired:     deterministicToken("reset-expired-" + suffix),
			Used:        deterministicToken("reset-used-" + suffix),
			NewPassword: RotatedPassword,
		},
		RecentRequestIDs: []string{
			"req_e2e_" + suffix + "_r01",
			"req_e2e_" + suffix + "_r02",
			"req_e2e_" + suffix + "_r03",
			"req_e2e_" + suffix + "_r04",
			"req_e2e_" + suffix + "_r05",
			"req_e2e_" + suffix + "_r06",
			"req_e2e_" + suffix + "_r07",
		},
		RecentErrorRequestIDs: []string{
			"req_e2e_" + suffix + "_r05",
			"req_e2e_" + suffix + "_r06",
			"req_e2e_" + suffix + "_r07",
		},
		DetailRequestID:      "req_e2e_" + suffix + "_r01",
		EstimatedRequestID:   "req_e2e_" + suffix + "_r06",
		ErrorDetailRequestID: "req_e2e_" + suffix + "_r05",
		UnknownRequestID:     "req_e2e_" + suffix + "_unknown",
	}

	// Extra keys on the main project: one disabled and one revoked, so the
	// /keys table and status filter have fixtures for every key state.
	disabledPlain := deterministicAPIKey("api-key-disabled-" + suffix)
	res.DisabledKey = &APIKeyResult{
		ID: "key_e2e_" + suffix + "_disabled", Name: "E2E 禁用 Key", Plaintext: disabledPlain,
		Last4: disabledPlain[len(disabledPlain)-4:],
	}
	revokedPlain := deterministicAPIKey("api-key-revoked-" + suffix)
	res.RevokedKey = &APIKeyResult{
		ID: "key_e2e_" + suffix + "_revoked", Name: "E2E 吊销 Key", Plaintext: revokedPlain,
		Last4: revokedPlain[len(revokedPlain)-4:],
	}

	for i := 0; i < ConsoleSlots; i++ {
		keyPlain := deterministicAPIKey(fmt.Sprintf("console-api-key-%s-%d", suffix, i))
		res.ConsoleOrgs = append(res.ConsoleOrgs, ConsoleOrgResult{
			ID:           fmt.Sprintf("org_e2e_%s_console_%d", suffix, i),
			Name:         fmt.Sprintf("E2E 控制台组织 %s %d", suffix, i),
			Owner:        Identity{ID: fmt.Sprintf("usr_e2e_%s_console_owner_%d", suffix, i), Email: fmt.Sprintf("console-owner-%s-%d@example.com", suffix, i), Password: pw, Role: "owner"},
			Member:       Identity{ID: fmt.Sprintf("usr_e2e_%s_console_member_%d", suffix, i), Email: fmt.Sprintf("console-member-%s-%d@example.com", suffix, i), Password: pw, Role: "viewer"},
			Project:      ProjectResult{ID: fmt.Sprintf("prj_e2e_%s_console_%d", suffix, i), Name: fmt.Sprintf("E2E 控制台项目 %s %d", suffix, i), Status: "active"},
			EmptyProject: ProjectResult{ID: fmt.Sprintf("prj_e2e_%s_console_empty_%d", suffix, i), Name: fmt.Sprintf("E2E 空项目 %s %d", suffix, i), Status: "active"},
			APIKey: APIKeyResult{
				ID:        fmt.Sprintf("key_e2e_%s_console_%d", suffix, i),
				Name:      fmt.Sprintf("E2E 控制台 Key %d", i),
				Plaintext: keyPlain,
				Last4:     keyPlain[len(keyPlain)-4:],
			},
			FreshOrgID:   fmt.Sprintf("org_e2e_%s_fresh_%d", suffix, i),
			FreshOrgName: fmt.Sprintf("E2E 空组织 %s %d", suffix, i),
			FreshOwner:   Identity{ID: fmt.Sprintf("usr_e2e_%s_fresh_owner_%d", suffix, i), Email: fmt.Sprintf("fresh-owner-%s-%d@example.com", suffix, i), Password: pw, Role: "owner"},
			Switcher:     Identity{ID: fmt.Sprintf("usr_e2e_%s_console_switcher_%d", suffix, i), Email: fmt.Sprintf("console-switcher-%s-%d@example.com", suffix, i), Password: pw, Role: "admin"},
			AltOrgID:     fmt.Sprintf("org_e2e_%s_console_alt_%d", suffix, i),
			AltOrgName:   fmt.Sprintf("E2E 控制台第二组织 %s %d", suffix, i),
		})
	}

	for i := 0; i < TokenSlots; i++ {
		tok := deterministicToken(fmt.Sprintf("invite-new-%s-%d", suffix, i))
		res.Invitations.NewAccount = append(res.Invitations.NewAccount, InvitationResult{
			ID:     fmt.Sprintf("inv_e2e_%s_new_%d", suffix, i),
			Token:  tok,
			Link:   inviteLink(tok),
			Email:  fmt.Sprintf("invitee-%s-%d@example.com", suffix, i),
			Role:   "developer",
			Status: "pending",
		})
		existingUser := Identity{
			ID:       fmt.Sprintf("usr_e2e_%s_existing_%d", suffix, i),
			Email:    fmt.Sprintf("existing-%s-%d@example.com", suffix, i),
			Password: pw,
			Role:     "developer",
		}
		tok = deterministicToken(fmt.Sprintf("invite-existing-%s-%d", suffix, i))
		res.Invitations.ExistingAccount = append(res.Invitations.ExistingAccount, InvitationResult{
			ID:     fmt.Sprintf("inv_e2e_%s_existing_%d", suffix, i),
			Token:  tok,
			Link:   inviteLink(tok),
			Email:  existingUser.Email,
			Role:   "admin",
			Status: "pending",
			User:   &existingUser,
		})
		tok = deterministicToken(fmt.Sprintf("reset-valid-%s-%d", suffix, i))
		res.ResetTokens.Valid = append(res.ResetTokens.Valid, tok)
		res.OpsUsers = append(res.OpsUsers, Identity{
			ID:       fmt.Sprintf("usr_e2e_%s_ops_%d", suffix, i),
			Email:    fmt.Sprintf("ops-target-%s-%d@example.com", suffix, i),
			Password: pw,
			Role:     "viewer",
		})
		res.OpsOrgs = append(res.OpsOrgs, OpsOrgResult{
			ID: fmt.Sprintf("org_e2e_%s_ops_%d", suffix, i), Name: fmt.Sprintf("E2E 运维组织 %s %d", suffix, i), Status: "active",
		})
		res.OpsProjects = append(res.OpsProjects, ProjectResult{
			ID: fmt.Sprintf("prj_e2e_%s_ops_%d", suffix, i), Name: fmt.Sprintf("E2E 运维项目 %s %d", suffix, i), Status: "active",
		})
	}
	_ = resetLink

	expiredTok := deterministicToken("invite-expired-" + suffix)
	res.Invitations.Expired = InvitationResult{
		ID: "inv_e2e_" + suffix + "_expired", Token: expiredTok, Link: inviteLink(expiredTok),
		Email: "expired-" + suffix + "@example.com", Role: "viewer", Status: "pending",
	}
	revokedTok := deterministicToken("invite-revoked-" + suffix)
	res.Invitations.Revoked = InvitationResult{
		ID: "inv_e2e_" + suffix + "_revoked", Token: revokedTok, Link: inviteLink(revokedTok),
		Email: "revoked-" + suffix + "@example.com", Role: "viewer", Status: "revoked",
	}
	acceptedTok := deterministicToken("invite-accepted-" + suffix)
	res.Invitations.Accepted = InvitationResult{
		ID: "inv_e2e_" + suffix + "_accepted", Token: acceptedTok, Link: inviteLink(acceptedTok),
		Email: "accepted-" + suffix + "@example.com", Role: "viewer", Status: "accepted",
	}
	return res
}

// deterministicToken derives a 43-character base64url token from a label so a
// re-run with the same suffix reproduces the same invitation/reset tokens.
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

// SeedAllowEnv is the explicit override that permits seeding a non-local
// database (e.g. a shared staging test instance) or an environment named
// production/prod.
const SeedAllowEnv = "SEED_ALLOW"

// CheckEnvironment guards the test-only seed command against accidental use
// against production data (docs/operations/testing-strategy.md §6: "仅开发/
// 测试环境、通过显式子命令/环境开关启用，永不进入生产默认行为"):
//
//   - APP_ENV or ENV set to production/prod is always refused (even with
//     SEED_ALLOW, the seeder must never run against production);
//   - a DSN whose host is not loopback (localhost, 127.0.0.1, ::1) is refused
//     unless SEED_ALLOW=1 is set explicitly.
//
// getenv is injectable for tests (nil uses os.Getenv).
func CheckEnvironment(dsn string, getenv func(string) string) error {
	if getenv == nil {
		getenv = os.Getenv
	}
	for _, name := range []string{"APP_ENV", "ENV"} {
		v := strings.ToLower(strings.TrimSpace(getenv(name)))
		if v == "production" || v == "prod" {
			return fmt.Errorf("seed: refusing to run with %s=%q: seed is a development/test-only command", name, v)
		}
	}
	u, err := url.Parse(dsn)
	if err != nil {
		return fmt.Errorf("seed: parse database URL: %w", err)
	}
	if !isLoopbackHost(u.Hostname()) && getenv(SeedAllowEnv) != "1" {
		return fmt.Errorf("seed: refusing non-local database host %q: seed is a development/test-only command (set %s=1 to override)", u.Hostname(), SeedAllowEnv)
	}
	return nil
}

func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.Trim(host, "[]"))
	if h == "localhost" || h == "::1" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// E2EDatabasePrefix is the name prefix of the per-run E2E databases created
// by `console-api seed` (web/scripts/e2e-backend.mjs). DropE2EDatabase only
// touches databases matching it.
const E2EDatabasePrefix = "sass_platform_e2e_"

// DropE2EDatabase drops the per-run E2E database named in dsn (used by the
// E2E harness on shutdown so repeated local runs do not fill the shared
// Postgres). Same guards as Run's CheckEnvironment, plus the name must carry
// the E2EDatabasePrefix — it can never drop sass_platform_test_v1 or any
// other database. A missing database is not an error.
func DropE2EDatabase(ctx context.Context, dsn string) error {
	if err := CheckEnvironment(dsn, os.Getenv); err != nil {
		return err
	}
	u, err := url.Parse(dsn)
	if err != nil {
		return fmt.Errorf("drop-e2e-db: parse database URL: %w", err)
	}
	name := strings.TrimPrefix(u.Path, "/")
	if !identRe.MatchString(name) || !strings.HasPrefix(name, E2EDatabasePrefix) {
		return fmt.Errorf("drop-e2e-db: refusing to drop database %q (must match %s[a-z0-9_]+)", name, E2EDatabasePrefix)
	}
	adminURL := *u
	adminURL.Path = "/postgres"
	admin, err := sql.Open("pgx", adminURL.String())
	if err != nil {
		return fmt.Errorf("drop-e2e-db: open admin database: %w", err)
	}
	defer admin.Close()
	if err := admin.PingContext(ctx); err != nil {
		return fmt.Errorf("drop-e2e-db: connect to admin database: %w", err)
	}
	// The name is validated against identRe above, so direct interpolation
	// cannot inject SQL.
	if _, err := admin.ExecContext(ctx, `DROP DATABASE IF EXISTS "`+name+`" WITH (FORCE)`); err != nil {
		return fmt.Errorf("drop-e2e-db: drop database %s: %w", name, err)
	}
	return nil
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
		// Another concurrent run may have created it between the check and
		// the CREATE (SQLSTATE 42P04 duplicate_database); treat as existing.
		if strings.Contains(err.Error(), "already exists") {
			return false, nil
		}
		return false, fmt.Errorf("seed: create database %s: %w", name, err)
	}
	return true, nil
}

func seedCatalog(ctx context.Context, db *sql.DB, catalogPath string) (gptID, claudeID string, err error) {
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
	if gptID, err = lookup("gpt-x", "mdl_e2e_gptx"); err != nil {
		return "", "", fmt.Errorf("seed: lookup model gpt-x: %w", err)
	}
	if claudeID, err = lookup("claude-x", "mdl_e2e_claudex"); err != nil {
		return "", "", fmt.Errorf("seed: lookup model claude-x: %w", err)
	}
	// /models page fixtures: embed-x is a 不扣预算模型 (pt_multiplier_micro 0),
	// claude-x carries a 1.5x discount (折后价) and gpt-x stays at 1.000000
	// (原价), so the card badges, discounted pt prices, sort=price and budget
	// filter all have deterministic fixtures. Idempotent UPDATEs.
	for name, mult := range map[string]int64{"embed-x": 0, "claude-x": 1500000, "gpt-x": 1000000} {
		if _, uerr := db.ExecContext(ctx, `UPDATE models SET pt_multiplier_micro = $1 WHERE model_name = $2`, mult, name); uerr != nil {
			return "", "", fmt.Errorf("seed: set %s pt_multiplier_micro: %w", name, uerr)
		}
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

func seedRows(ctx context.Context, db *sql.DB, res *Result, now time.Time, gptID, claudeID string) error {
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

	// Organizations.
	if err := exec(`INSERT INTO organizations (id, name, status) VALUES ($1, $2, 'active'), ($3, $4, 'active')
		ON CONFLICT (id) DO NOTHING`, res.OrgID, res.OrgName, res.OtherOrgID, res.OtherOrgName); err != nil {
		return err
	}

	// Users. Password hashes are cached per distinct password (the seeded
	// accounts share the default password), keeping the seed fast.
	hashCache := map[string]string{}
	insertUser := func(id Identity) error {
		hash, ok := hashCache[id.Password]
		if !ok {
			h, herr := password.Hash(id.Password)
			if herr != nil {
				return fmt.Errorf("seed: hash password: %w", herr)
			}
			hash = h
			hashCache[id.Password] = h
		}
		return exec(`INSERT INTO users (user_id, email, password_hash, status, email_verified_at)
			VALUES ($1, $2, $3, 'active', $4) ON CONFLICT (user_id) DO NOTHING`, id.ID, id.Email, hash, now)
	}
	for _, id := range []Identity{res.Owner, res.Admin, res.Viewer, res.ResetUser, res.Switcher, res.Developer} {
		if err := insertUser(id); err != nil {
			return err
		}
	}
	for i := range res.Invitations.ExistingAccount {
		if u := res.Invitations.ExistingAccount[i].User; u != nil {
			if err := insertUser(*u); err != nil {
				return err
			}
		}
	}
	for _, target := range res.OpsUsers {
		if err := insertUser(target); err != nil {
			return err
		}
	}
	for i := range res.ConsoleOrgs {
		for _, u := range []Identity{res.ConsoleOrgs[i].Owner, res.ConsoleOrgs[i].Member, res.ConsoleOrgs[i].FreshOwner, res.ConsoleOrgs[i].Switcher} {
			if err := insertUser(u); err != nil {
				return err
			}
		}
	}
	// Seeded ops admin account for the /ops E2E flows (IMP-16). ops_users is
	// fully isolated from tenant users; the hash reuses the cached password.
	if err := exec(`INSERT INTO ops_users (ops_user_id, email, password_hash, status, created_at, updated_at)
		VALUES ($1, $2, $3, 'active', $4, $4) ON CONFLICT (ops_user_id) DO NOTHING`,
		res.OpsAdmin.ID, res.OpsAdmin.Email, hashCache[res.OpsAdmin.Password], now); err != nil {
		return err
	}

	// Memberships: owner is owner in the main org and admin in the second
	// org (multi-org switcher); viewer is a viewer in the main org; the reset
	// user and the existing-account invitees are developers in the second org.
	memberships := []struct{ memID, userID, orgID, role string }{
		{"mem_e2e_" + res.Suffix + "_owner", res.Owner.ID, res.OrgID, "owner"},
		{"mem_e2e_" + res.Suffix + "_owner_two", res.Owner.ID, res.OtherOrgID, "admin"},
		{"mem_e2e_" + res.Suffix + "_admin", res.Admin.ID, res.OrgID, "admin"},
		{"mem_e2e_" + res.Suffix + "_developer", res.Developer.ID, res.OrgID, "developer"},
		{"mem_e2e_" + res.Suffix + "_viewer", res.Viewer.ID, res.OrgID, "viewer"},
		{"mem_e2e_" + res.Suffix + "_reset", res.ResetUser.ID, res.OtherOrgID, "developer"},
		{"mem_e2e_" + res.Suffix + "_switcher_main", res.Switcher.ID, res.OrgID, "admin"},
		{"mem_e2e_" + res.Suffix + "_switcher_two", res.Switcher.ID, res.OtherOrgID, "developer"},
	}
	for i, target := range res.OpsUsers {
		memberships = append(memberships, struct{ memID, userID, orgID, role string }{
			fmt.Sprintf("mem_e2e_%s_ops_%d", res.Suffix, i), target.ID, res.OrgID, "viewer",
		})
	}
	for i, inv := range res.Invitations.ExistingAccount {
		if inv.User == nil {
			continue
		}
		memberships = append(memberships, struct{ memID, userID, orgID, role string }{
			fmt.Sprintf("mem_e2e_%s_existing_%d", res.Suffix, i), inv.User.ID, res.OtherOrgID, inv.User.Role,
		})
	}
	for _, m := range memberships {
		if err := exec(`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ($1, $2, $3, $4, 'active')
			ON CONFLICT (mem_id) DO NOTHING`, m.memID, m.userID, m.orgID, m.role); err != nil {
			return err
		}
	}

	// Per-(viewport, retry) isolated Organizations (Owner + Viewer member, no
	// projects) for the write-heavy /projects and /members console flows.
	for i, org := range res.ConsoleOrgs {
		if err := exec(`INSERT INTO organizations (id, name, status) VALUES ($1, $2, 'active')
			ON CONFLICT (id) DO NOTHING`, org.ID, org.Name); err != nil {
			return err
		}
		for j, m := range []struct {
			role string
			id   Identity
		}{{"owner", org.Owner}, {"viewer", org.Member}} {
			if err := exec(`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ($1, $2, $3, $4, 'active')
				ON CONFLICT (mem_id) DO NOTHING`,
				fmt.Sprintf("mem_e2e_%s_console_%d_%d", res.Suffix, i, j), m.id.ID, org.ID, m.role); err != nil {
				return err
			}
		}
		// Two active Projects (one with a Key, one empty for the /keys empty
		// state) per console org so the /keys and /projects write flows never
		// race the shared tenant fixtures.
		for k, proj := range []ProjectResult{org.Project, org.EmptyProject} {
			if err := exec(`INSERT INTO projects (id, org_id, name, status, created_at, updated_at, archived_at)
				VALUES ($1, $2, $3, 'active', $4, $4, NULL) ON CONFLICT (id) DO NOTHING`,
				proj.ID, org.ID, proj.Name, now.Add(time.Duration(i*2+k)*time.Second)); err != nil {
				return err
			}
			if err := exec(`INSERT INTO quotas (org_id, project_id, rpm, tpm, concurrency, monthly_token_quota)
				VALUES ($1, $2, 600, 200000, 50, 10000000) ON CONFLICT (project_id) DO NOTHING`, org.ID, proj.ID); err != nil {
				return err
			}
		}
		proj := org.Project
		// Fresh org: no projects, no calls, no invitations (console empty states).
		if err := exec(`INSERT INTO organizations (id, name, status) VALUES ($1, $2, 'active')
			ON CONFLICT (id) DO NOTHING`, org.FreshOrgID, org.FreshOrgName); err != nil {
			return err
		}
		if err := exec(`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ($1, $2, $3, 'owner', 'active')
			ON CONFLICT (mem_id) DO NOTHING`,
			fmt.Sprintf("mem_e2e_%s_fresh_%d", res.Suffix, i), org.FreshOwner.ID, org.FreshOrgID); err != nil {
			return err
		}
		// Console switcher: admin here (joined first → login default) and
		// owner of AltOrg, for the /members org-switcher flow.
		if err := exec(`INSERT INTO organizations (id, name, status) VALUES ($1, $2, 'active') ON CONFLICT (id) DO NOTHING`,
			org.AltOrgID, org.AltOrgName); err != nil {
			return err
		}
		if err := exec(`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES
			($1, $2, $3, 'admin', 'active'),
			($4, $2, $5, 'owner', 'active')
			ON CONFLICT (mem_id) DO NOTHING`,
			fmt.Sprintf("mem_e2e_%s_console_sw_%d", res.Suffix, i), org.Switcher.ID, org.ID,
			fmt.Sprintf("mem_e2e_%s_console_sw_alt_%d", res.Suffix, i), org.AltOrgID); err != nil {
			return err
		}
		if err := exec(`INSERT INTO api_keys (key_id, org_id, project_id, name, key_hash, last4, status, created_by, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, 'active', $7, $8) ON CONFLICT (key_id) DO NOTHING`,
			org.APIKey.ID, org.ID, proj.ID, org.APIKey.Name,
			token.HashSecret(org.APIKey.Plaintext), org.APIKey.Last4, org.Owner.ID,
			now.Add(-30*time.Minute)); err != nil {
			return err
		}
	}

	// Ops-only Organizations and Projects (one active project each, isolated
	// from the tenant fixtures) for the suspend/resume and quota-edit specs.
	for i, org := range res.OpsOrgs {
		proj := res.OpsProjects[i]
		if err := exec(`INSERT INTO organizations (id, name, status) VALUES ($1, $2, 'active')
			ON CONFLICT (id) DO NOTHING`, org.ID, org.Name); err != nil {
			return err
		}
		if err := exec(`INSERT INTO projects (id, org_id, name, status, created_at, updated_at, archived_at)
			VALUES ($1, $2, $3, 'active', $4, $4, NULL) ON CONFLICT (id) DO NOTHING`,
			proj.ID, org.ID, proj.Name, now.Add(time.Duration(i)*time.Second)); err != nil {
			return err
		}
		if err := exec(`INSERT INTO quotas (org_id, project_id, rpm, tpm, concurrency, monthly_token_quota)
			VALUES ($1, $2, 600, 200000, 50, 10000000) ON CONFLICT (project_id) DO NOTHING`, org.ID, proj.ID); err != nil {
			return err
		}
	}

	// Projects: active main (created earliest), active second (created later,
	// for the header Project selector) and an archived project.
	if err := exec(`INSERT INTO projects (id, org_id, name, status, created_at, updated_at, archived_at) VALUES
		($1, $2, $3, 'active', $7, $7, NULL),
		($4, $2, $5, 'active', $8, $8, NULL),
		($6, $2, $9, 'archived', $10, $10, $10)
		ON CONFLICT (id) DO NOTHING`,
		res.Project.ID, res.OrgID, res.Project.Name,
		res.SecondProject.ID, res.SecondProject.Name,
		res.ArchivedProject.ID,
		now.Add(-2*time.Hour), now.Add(-1*time.Hour),
		res.ArchivedProject.Name, now); err != nil {
		return err
	}
	// Quotas (defaults: RPM 600 / TPM 200000 / concurrency 50 / monthly 10M).
	if err := exec(`INSERT INTO quotas (org_id, project_id, rpm, tpm, concurrency, monthly_token_quota) VALUES
		($1, $2, 600, 200000, 50, 10000000),
		($1, $3, 600, 200000, 50, 10000000),
		($1, $4, 600, 200000, 50, 10000000)
		ON CONFLICT (project_id) DO NOTHING`,
		res.OrgID, res.Project.ID, res.SecondProject.ID, res.ArchivedProject.ID); err != nil {
		return err
	}

	// API keys on the main project: the active main key plus a disabled and a
	// revoked key so the /keys status filter and chips have every state.
	if err := exec(`INSERT INTO api_keys (key_id, org_id, project_id, name, key_hash, last4, status, created_by, last_used_at, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, 'active', $7, $8, $9) ON CONFLICT (key_id) DO NOTHING`,
		res.APIKey.ID, res.OrgID, res.Project.ID, res.APIKey.Name,
		token.HashSecret(res.APIKey.Plaintext), res.APIKey.Last4, res.Owner.ID,
		now.Add(-10*time.Minute), now.Add(-4*time.Hour)); err != nil {
		return err
	}
	if res.DisabledKey != nil {
		if err := exec(`INSERT INTO api_keys (key_id, org_id, project_id, name, key_hash, last4, status, created_by, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, 'disabled', $7, $8) ON CONFLICT (key_id) DO NOTHING`,
			res.DisabledKey.ID, res.OrgID, res.Project.ID, res.DisabledKey.Name,
			token.HashSecret(res.DisabledKey.Plaintext), res.DisabledKey.Last4, res.Owner.ID,
			now.Add(-3*time.Hour)); err != nil {
			return err
		}
	}
	if res.RevokedKey != nil {
		if err := exec(`INSERT INTO api_keys (key_id, org_id, project_id, name, key_hash, last4, status, created_by, created_at, revoked_at)
			VALUES ($1, $2, $3, $4, $5, $6, 'revoked', $7, $8, $9) ON CONFLICT (key_id) DO NOTHING`,
			res.RevokedKey.ID, res.OrgID, res.Project.ID, res.RevokedKey.Name,
			token.HashSecret(res.RevokedKey.Plaintext), res.RevokedKey.Last4, res.Owner.ID,
			now.Add(-3*time.Hour), now.Add(-1*time.Hour)); err != nil {
			return err
		}
	}

	// Invitations.
	insertInvite := func(inv *InvitationResult, status string, expires time.Time) error {
		if err := exec(`INSERT INTO invitations (inv_id, org_id, email, role, token_hash, invited_by, status, expires_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8) ON CONFLICT (inv_id) DO NOTHING`,
			inv.ID, res.OrgID, inv.Email, inv.Role, token.HashSecret(inv.Token), res.Owner.ID, status, expires); err != nil {
			return err
		}
		inv.Status = status
		return nil
	}
	for i := range res.Invitations.NewAccount {
		if err := insertInvite(&res.Invitations.NewAccount[i], "pending", now.Add(7*24*time.Hour)); err != nil {
			return err
		}
	}
	for i := range res.Invitations.ExistingAccount {
		if err := insertInvite(&res.Invitations.ExistingAccount[i], "pending", now.Add(7*24*time.Hour)); err != nil {
			return err
		}
	}
	if err := insertInvite(&res.Invitations.Expired, "pending", now.Add(-24*time.Hour)); err != nil {
		return err
	}
	if err := insertInvite(&res.Invitations.Revoked, "revoked", now.Add(7*24*time.Hour)); err != nil {
		return err
	}
	if err := insertInvite(&res.Invitations.Accepted, "accepted", now.Add(7*24*time.Hour)); err != nil {
		return err
	}

	// Password reset tokens for the /reset/[token] page: TokenSlots valid
	// tokens for ResetUser plus expired and used status fixtures.
	insertReset := func(tokenID, plain string, expires time.Time, usedAt *time.Time) error {
		return exec(`INSERT INTO password_reset_tokens (token_id, user_id, token_hash, created_by, expires_at, used_at)
			VALUES ($1, $2, $3, 'opu_e2e', $4, $5) ON CONFLICT (token_id) DO NOTHING`,
			tokenID, res.ResetUser.ID, token.HashSecret(plain), expires, usedAt)
	}
	for i, tok := range res.ResetTokens.Valid {
		if err := insertReset(fmt.Sprintf("prt_e2e_%s_valid_%d", res.Suffix, i), tok, now.Add(time.Hour), nil); err != nil {
			return err
		}
	}
	if err := insertReset("prt_e2e_"+res.Suffix+"_expired", res.ResetTokens.Expired, now.Add(-time.Minute), nil); err != nil {
		return err
	}
	usedAt := now.Add(-time.Minute)
	if err := insertReset("prt_e2e_"+res.Suffix+"_used", res.ResetTokens.Used, now.Add(time.Hour), &usedAt); err != nil {
		return err
	}

	// Fixed timestamps inside the current UTC month so re-runs keep the same
	// partition rows (idempotent) and stay inside provisioned partitions.
	base := time.Date(now.Year(), now.Month(), 1, 1, 0, 0, 0, time.UTC)
	if err := seedCallAndUsage(ctx, tx, res, base, gptID, claudeID); err != nil {
		return err
	}
	if err := seedRecentCallRecords(ctx, tx, res, now, gptID, claudeID); err != nil {
		return err
	}
	if err := seedRecentUsageAggregates(ctx, tx, res, now, gptID, claudeID); err != nil {
		return err
	}
	if err := seedAuditEvents(ctx, tx, res, now); err != nil {
		return err
	}
	if err := seedConsolePersonalUsage(ctx, tx, res, base, now, gptID, claudeID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("seed: commit: %w", err)
	}
	return nil
}

// seedRecentCallRecords inserts call records inside the default /logs window
// (the last 24h) so the list, filters, detail drawer and overview anomalies
// have deterministic fixtures: four successful calls (the detail record with
// TTFT/token snapshot/UsageEvent), a 400 context-length preflight rejection,
// a 502 estimated upstream error and a 429 rate limit.
func seedRecentCallRecords(ctx context.Context, tx *sql.Tx, res *Result, now time.Time, gptID, claudeID string) error {
	type recentCall struct {
		requestID   string
		minutesAgo  int
		endpoint    string
		stream      bool
		model       string
		modelID     string
		status      int
		errorCode   *string
		errorMsg    *string
		latencyMs   int
		ttftMs      *int
		metered     bool
		usageNote   *string
		snapshot    string
		upstreamErr string
		input       int64
		output      int64
		estimated   bool
		eventStatus string
	}
	t1 := 240
	t2 := 520
	ids := res.RecentRequestIDs
	calls := []recentCall{
		{
			requestID: ids[0], minutesAgo: 8, endpoint: "/v1/chat/completions", stream: true,
			model: "gpt-x", modelID: gptID, status: 200, latencyMs: 1840, ttftMs: &t1, metered: true,
			snapshot: `{"input_tokens":1200,"output_tokens":350,"cache_read_tokens":240,"total_tokens":1550,"estimated":false}`,
			input:    1200, output: 350, eventStatus: "success",
		},
		{
			requestID: ids[1], minutesAgo: 22, endpoint: "/v1/chat/completions", stream: false,
			model: "claude-x", modelID: claudeID, status: 200, latencyMs: 2650, metered: true,
			snapshot: `{"input_tokens":2100,"output_tokens":800,"cache_read_tokens":0,"total_tokens":2900,"estimated":false}`,
			input:    2100, output: 800, eventStatus: "success",
		},
		{
			requestID: ids[2], minutesAgo: 41, endpoint: "/v1/embeddings", stream: false,
			model: "gpt-x", modelID: gptID, status: 200, latencyMs: 180, metered: true,
			snapshot: `{"input_tokens":400,"output_tokens":0,"cache_read_tokens":0,"total_tokens":400,"estimated":false}`,
			input:    400, output: 0, eventStatus: "success",
		},
		{
			requestID: ids[3], minutesAgo: 65, endpoint: "/v1/chat/completions", stream: true,
			model: "gpt-x", modelID: gptID, status: 200, latencyMs: 990, ttftMs: &t2, metered: true,
			snapshot: `{"input_tokens":900,"output_tokens":300,"cache_read_tokens":0,"total_tokens":1200,"estimated":false}`,
			input:    900, output: 300, eventStatus: "success",
		},
		{
			requestID: res.ErrorDetailRequestID, minutesAgo: 95, endpoint: "/v1/chat/completions", stream: false,
			model: "gpt-x", modelID: gptID, status: 400,
			errorCode: strPtr("context_length_exceeded"), errorMsg: strPtr("The input exceeds the model context window."),
			latencyMs: 4, metered: false, usageNote: strPtr("preflight_rejected"),
		},
		{
			requestID: res.EstimatedRequestID, minutesAgo: 130, endpoint: "/v1/chat/completions", stream: true,
			model: "claude-x", modelID: claudeID, status: 502,
			errorCode: strPtr("upstream_error"), errorMsg: strPtr("The upstream returned an invalid response."),
			latencyMs: 11500, metered: true, usageNote: strPtr("usage_missing_interrupted"),
			snapshot:    `{"input_tokens":640,"output_tokens":120,"cache_read_tokens":0,"total_tokens":760,"estimated":true}`,
			upstreamErr: `{"type":"upstream_error","code":"bad_gateway","message":"upstream connection reset"}`,
			input:       640, output: 120, estimated: true, eventStatus: "interrupted",
		},
		{
			requestID: ids[6], minutesAgo: 170, endpoint: "/v1/chat/completions", stream: true,
			model: "gpt-x", modelID: gptID, status: 429,
			errorCode: strPtr("rate_limit_exceeded"), errorMsg: strPtr("Rate limit exceeded: requests per minute limit is 600"),
			latencyMs: 6, metered: false, usageNote: strPtr("preflight_rejected"),
		},
	}

	for _, c := range calls {
		// Truncate to the hour so re-runs inside the same hour are idempotent
		// while every record stays inside the default last-24h window.
		recordedAt := now.UTC().Truncate(time.Hour).Add(-time.Duration(c.minutesAgo) * time.Minute)
		var snapshot, upstream any
		if c.snapshot != "" {
			snapshot = c.snapshot
		}
		if c.upstreamErr != "" {
			upstream = c.upstreamErr
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO call_records
			(request_id, org_id, project_id, api_key_id, endpoint, stream, model, http_status, error_code, error_message, latency_ms, ttft_ms, metered, usage_note, token_snapshot, upstream_error, recorded_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15::jsonb, $16::jsonb, $17)
			ON CONFLICT (request_id, recorded_at) DO NOTHING`,
			c.requestID, res.OrgID, res.Project.ID, res.APIKey.ID, c.endpoint, c.stream, c.model, c.status,
			c.errorCode, c.errorMsg, c.latencyMs, c.ttftMs, c.metered, c.usageNote, snapshot, upstream, recordedAt); err != nil {
			return fmt.Errorf("seed: insert recent call record: %w", err)
		}
		if c.input == 0 && c.output == 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO usage_events
			(request_id, org_id, project_id, api_key_id, model_id, model_name, input_tokens, output_tokens, cache_read_tokens, total_tokens, estimated, status, event_time)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 0, $9, $10, $11, $12)
			ON CONFLICT (request_id, event_time) DO NOTHING`,
			c.requestID, res.OrgID, res.Project.ID, res.APIKey.ID, c.modelID, c.model, c.input, c.output,
			c.input+c.output, c.estimated, c.eventStatus, recordedAt); err != nil {
			return fmt.Errorf("seed: insert recent usage event: %w", err)
		}
	}
	return nil
}

// seedRecentUsageAggregates inserts hour buckets for the last day and day
// buckets for the last week (main project, both models) so the /usage page's
// default 7d range and the model ranking have deterministic data.
func seedRecentUsageAggregates(ctx context.Context, tx *sql.Tx, res *Result, now time.Time, gptID, claudeID string) error {
	type agg struct {
		granularity string
		bucket      time.Time
		projectID   string
		modelID     string
		modelName   string
		requests    int64
		input       int64
		output      int64
		cache       int64
		total       int64
	}
	hour := now.UTC().Truncate(time.Hour)
	day := time.Date(now.UTC().Year(), now.UTC().Month(), now.UTC().Day(), 0, 0, 0, 0, time.UTC)
	var aggs []agg
	// Hour buckets: the last 6 hours, alternating models.
	for i := 0; i < 6; i++ {
		at := hour.Add(-time.Duration(i) * time.Hour)
		modelID, modelName := gptID, "gpt-x"
		if i%3 == 1 {
			modelID, modelName = claudeID, "claude-x"
		}
		aggs = append(aggs, agg{"hour", at, res.Project.ID, modelID, modelName, int64(4 + i), int64(1000 + 100*i), int64(300 + 50*i), int64(100), int64(1300 + 150*i)})
	}
	// Day buckets: the last 7 days (today included), main project + models.
	for i := 0; i < 7; i++ {
		at := day.AddDate(0, 0, -i)
		aggs = append(aggs,
			agg{"day", at, res.Project.ID, gptID, "gpt-x", int64(20 + i*3), int64(12000 + i*500), int64(3000 + i*100), int64(1000), int64(15000 + i*600)},
			agg{"day", at, res.Project.ID, claudeID, "claude-x", int64(8 + i), int64(6000 + i*200), int64(1800 + i*50), int64(0), int64(7800 + i*250)},
		)
	}
	// One day bucket on the second project so the project selector changes data.
	aggs = append(aggs, agg{"day", day, res.SecondProject.ID, gptID, "gpt-x", 5, 3000, 800, 0, 3800})
	_ = claudeID
	for _, a := range aggs {
		if _, err := tx.ExecContext(ctx, `INSERT INTO usage_aggregates
			(granularity, bucket_start, org_id, project_id, api_key_id, model_id, requests, input_tokens, output_tokens, cache_read_tokens, total_tokens, interrupted_requests, estimated_events)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, 0, 0)
			ON CONFLICT (granularity, bucket_start, project_id, api_key_id, model_id, user_id) DO NOTHING`,
			a.granularity, a.bucket, res.OrgID, a.projectID, res.APIKey.ID, a.modelID,
			a.requests, a.input, a.output, a.cache, a.total); err != nil {
			return fmt.Errorf("seed: insert recent aggregate (%s %s %s): %w", a.granularity, a.modelName, a.projectID, err)
		}
	}
	return nil
}

// seedConsolePersonalUsage gives every isolated console org's Owner a
// deterministic current-UTC-month personal usage footprint for the /personal
// quota card and /members 个人额度 column: 30 pt on gpt-x + 12.5 pt on
// claude-x = 42.5 pt used (of the 200 pt platform default, 21.3%), plus day
// aggregates for 5 requests / 2,300 tokens / 2 covered models. All timestamps
// are fixed inside the current UTC month so re-runs stay idempotent.
func seedConsolePersonalUsage(ctx context.Context, tx *sql.Tx, res *Result, base, now time.Time, gptID, claudeID string) error {
	day := time.Date(now.UTC().Year(), now.UTC().Month(), 1, 0, 0, 0, 0, time.UTC)
	for i := range res.ConsoleOrgs {
		org := res.ConsoleOrgs[i]
		at := base.Add(time.Duration(i%50) * time.Minute)
		rows := []struct {
			requestID string
			modelID   string
			modelName string
			ptMicro   int64
		}{
			{fmt.Sprintf("req_e2e_%s_console_%d_pq1", res.Suffix, i), gptID, "gpt-x", 30_000_000},
			{fmt.Sprintf("req_e2e_%s_console_%d_pq2", res.Suffix, i), claudeID, "claude-x", 12_500_000},
		}
		for _, r := range rows {
			if _, err := tx.ExecContext(ctx, `INSERT INTO usage_costs
				(request_id, event_time, org_id, project_id, api_key_id, user_id, model_id, model_name,
				 list_cost_micro, multiplier_micro, pt_micro, price_version_id)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 1000000, $9, NULL)
				ON CONFLICT (request_id, event_time) DO NOTHING`,
				r.requestID, at, org.ID, org.Project.ID, org.APIKey.ID, org.Owner.ID,
				r.modelID, r.modelName, r.ptMicro); err != nil {
				return fmt.Errorf("seed: insert console personal usage_costs: %w", err)
			}
		}
		aggs := []struct {
			modelID string
			reqs    int64
			tokens  int64
		}{
			{gptID, 3, 1500},
			{claudeID, 2, 800},
		}
		for _, a := range aggs {
			if _, err := tx.ExecContext(ctx, `INSERT INTO usage_aggregates
				(granularity, bucket_start, org_id, project_id, api_key_id, model_id, user_id,
				 requests, input_tokens, output_tokens, cache_read_tokens, total_tokens)
				VALUES ('day', $1, $2, $3, $4, $5, $6, $7, $8, 0, 0, $8)
				ON CONFLICT (granularity, bucket_start, project_id, api_key_id, model_id, user_id) DO NOTHING`,
				day, org.ID, org.Project.ID, org.APIKey.ID, a.modelID, org.Owner.ID, a.reqs, a.tokens); err != nil {
				return fmt.Errorf("seed: insert console personal usage_aggregates: %w", err)
			}
		}
	}
	return seedConsolePersonalUsageViews(ctx, tx, res, now, gptID, claudeID)
}

// seedConsolePersonalUsageViews gives the console-org Viewer member of every
// slot of test index PersonalUsageSlotIndex (indexes 72..77) a deterministic
// personal usage footprint for the /personal 用量与花费 E2E flows. Rows are
// anchored to the current hour (and the hour before when that stays inside the
// viewer's local「今天」window — Asia/Shanghai midnight, and the current UTC
// month), so the default 今天/按小时 view, the 本月 KPI and the by-model
// breakdown match the same fixed figures at any run time:
//
//	gpt-x:    2 requests, input 1500 (cache 500), output 700, tokens 2500, 3.5 pt
//	claude-x: 1 request,  input 800  (cache 200), output 200, tokens 1200, 2.5 pt
//	totals:   3 requests, tokens 3700, 6.0 pt, 2 covered models
//
// The owner of the same console org also carries a 99 pt ledger row in the
// same hour so the viewer's isolation (own data only) is observable.
func seedConsolePersonalUsageViews(ctx context.Context, tx *sql.Tx, res *Result, now time.Time, gptID, claudeID string) error {
	first := PersonalUsageSlotIndex * SlotsPerTest
	if first >= len(res.ConsoleOrgs) {
		return nil
	}
	now = now.UTC()
	anchor := now.Truncate(time.Hour)
	earlier := anchor.Add(-time.Hour)
	// Keep both buckets inside the viewer's local today (Asia/Shanghai,
	// UTC+8, no DST: local date = UTC date shifted +8h; local midnight in UTC
	// = local date 00:00 − 8h) and the current UTC month.
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	local := now.Add(8 * time.Hour)
	localDayStart := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC).Add(-8 * time.Hour)
	if earlier.Before(localDayStart) || earlier.Before(monthStart) {
		earlier = anchor
	}
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)

	type usageRow struct {
		bucket    time.Time
		userID    string
		modelID   string
		modelName string
		requests  int64
		input     int64
		output    int64
		cache     int64
		total     int64
		ptMicro   int64
		requestID string
	}
	type dayAgg struct {
		modelID string
		reqs    int64
		input   int64
		output  int64
		cache   int64
		total   int64
	}
	viewerDays := []dayAgg{
		{gptID, 2, 1500, 700, 500, 2500},
		{claudeID, 1, 800, 200, 200, 1200},
	}

	last := first + SlotsPerTest
	if last > len(res.ConsoleOrgs) {
		last = len(res.ConsoleOrgs)
	}
	for slot := first; slot < last; slot++ {
		org := res.ConsoleOrgs[slot]
		rows := []usageRow{
			{earlier, org.Member.ID, gptID, "gpt-x", 1, 800, 300, 200, 1100, 1_500_000, fmt.Sprintf("req_e2e_%s_console_%d_pv1", res.Suffix, slot)},
			{anchor, org.Member.ID, gptID, "gpt-x", 1, 700, 400, 300, 1400, 2_000_000, fmt.Sprintf("req_e2e_%s_console_%d_pv2", res.Suffix, slot)},
			{anchor, org.Member.ID, claudeID, "claude-x", 1, 800, 200, 200, 1200, 2_500_000, fmt.Sprintf("req_e2e_%s_console_%d_pv3", res.Suffix, slot)},
			// Owner noise: never visible to the viewer (own data only).
			{anchor, org.Owner.ID, gptID, "gpt-x", 1, 500, 500, 0, 1000, 99_000_000, fmt.Sprintf("req_e2e_%s_console_%d_pv_owner", res.Suffix, slot)},
		}
		for _, r := range rows {
			if _, err := tx.ExecContext(ctx, `INSERT INTO usage_costs
				(request_id, event_time, org_id, project_id, api_key_id, user_id, model_id, model_name,
				 list_cost_micro, multiplier_micro, pt_micro, price_version_id)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 1000000, $9, NULL)
				ON CONFLICT (request_id, event_time) DO NOTHING`,
				r.requestID, r.bucket, org.ID, org.Project.ID, org.APIKey.ID, r.userID,
				r.modelID, r.modelName, r.ptMicro); err != nil {
				return fmt.Errorf("seed: insert console personal usage view cost: %w", err)
			}
		}
		// Hour aggregate rows keyed by (hour bucket, user, model).
		type aggKey struct {
			bucket  time.Time
			userID  string
			modelID string
		}
		agg := map[aggKey]usageRow{}
		for _, r := range rows {
			k := aggKey{r.bucket, r.userID, r.modelID}
			a := agg[k]
			a.bucket, a.userID, a.modelID, a.modelName = r.bucket, r.userID, r.modelID, r.modelName
			a.requests += r.requests
			a.input += r.input
			a.output += r.output
			a.cache += r.cache
			a.total += r.total
			agg[k] = a
		}
		for _, a := range agg {
			if _, err := tx.ExecContext(ctx, `INSERT INTO usage_aggregates
				(granularity, bucket_start, org_id, project_id, api_key_id, model_id, user_id,
				 requests, input_tokens, output_tokens, cache_read_tokens, total_tokens)
				VALUES ('hour', $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
				ON CONFLICT (granularity, bucket_start, project_id, api_key_id, model_id, user_id) DO NOTHING`,
				a.bucket, org.ID, org.Project.ID, org.APIKey.ID, a.modelID, a.userID,
				a.requests, a.input, a.output, a.cache, a.total); err != nil {
				return fmt.Errorf("seed: insert console personal usage view aggregate (%s): %w", a.modelName, err)
			}
		}
		// Day aggregates for the current UTC month so the 本月 KPI and the day
		// granularity (7d/14d/30d, single-model trend) see the same figures.
		for _, a := range viewerDays {
			if _, err := tx.ExecContext(ctx, `INSERT INTO usage_aggregates
				(granularity, bucket_start, org_id, project_id, api_key_id, model_id, user_id,
				 requests, input_tokens, output_tokens, cache_read_tokens, total_tokens)
				VALUES ('day', $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
				ON CONFLICT (granularity, bucket_start, project_id, api_key_id, model_id, user_id) DO NOTHING`,
				day, org.ID, org.Project.ID, org.APIKey.ID, a.modelID, org.Member.ID,
				a.reqs, a.input, a.output, a.cache, a.total); err != nil {
				return fmt.Errorf("seed: insert console personal usage view day aggregate: %w", err)
			}
		}
	}
	return nil
}

// seedAuditEvents includes one key audit row for the main key so
// GET /keys/:id/events (Owner/Admin) has a fixture.
func seedAuditEvents(ctx context.Context, tx *sql.Tx, res *Result, now time.Time) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO audit_events
		(event_id, org_id, actor, action, target_type, target_id, before, after, ip, user_agent, created_at)
		VALUES ($1, $2, $3, 'api_key.created', 'api_key', $4, '{}'::jsonb, $5::jsonb, '203.0.113.10', 'E2E Agent/1.0', $6)
		ON CONFLICT (event_id, created_at) DO NOTHING`,
		"aev_e2e_"+res.Suffix+"_key_created", res.OrgID, res.Owner.ID, res.APIKey.ID,
		fmt.Sprintf(`{"name":%q,"status":"active","last4":%q}`, res.APIKey.Name, res.APIKey.Last4),
		// Fixed timestamp at month start keeps re-runs idempotent (the unique
		// key of a partitioned append-only table is (event_id, created_at)).
		time.Date(now.UTC().Year(), now.UTC().Month(), 1, 0, 0, 0, 0, time.UTC)); err != nil {
		return fmt.Errorf("seed: insert audit event: %w", err)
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
		if i >= len(res.RequestIDs) {
			break
		}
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
		if _, err := tx.ExecContext(ctx, `INSERT INTO usage_events
			(request_id, org_id, project_id, api_key_id, model_id, model_name, input_tokens, output_tokens, cache_read_tokens, total_tokens, estimated, status, event_time)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 0, $9, false, 'success', $10)
			ON CONFLICT (request_id, event_time) DO NOTHING`,
			requestID, res.OrgID, res.Project.ID, res.APIKey.ID, c.modelID, c.model, c.inputTokens, c.outputTokens, total, recordedAt); err != nil {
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
			ON CONFLICT (granularity, bucket_start, project_id, api_key_id, model_id, user_id) DO NOTHING`,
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
