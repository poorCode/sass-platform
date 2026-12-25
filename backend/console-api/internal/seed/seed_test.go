// Package seed_test covers the test-only `console-api seed` subcommand
// (docs/operations/testing-strategy.md §6): it writes deterministic E2E
// fixtures (Organization, Owner, Project, API Key, call records, usage
// aggregates, invitations) under a unique per-run suffix.
package seed_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/seed"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/token"
)

func TestRun_SeedsDeterministicFixturesAndIsIdempotent(t *testing.T) {
	t.Parallel()
	db, dsn := dbtest.TempDB(t)
	suffix := "e2e_unit01"
	outPath := filepath.Join(t.TempDir(), "seed.json")
	opts := seed.Options{
		DatabaseURL: dsn,
		Suffix:      suffix,
		Password:    "E2E-Correct-Horse-Battery-42",
		SiteOrigin:  "http://127.0.0.1:3200",
		OutPath:     outPath,
	}

	res, err := seed.Run(context.Background(), opts)
	if err != nil {
		t.Fatalf("seed.Run: %v", err)
	}

	// Deterministic IDs derived from the run suffix.
	if res.Suffix != suffix || res.OrgID != "org_e2e_"+suffix || res.OrgName == "" {
		t.Fatalf("result header = %+v", res)
	}
	if res.Owner.ID != "usr_e2e_"+suffix+"_owner" || res.Owner.Email != "owner-"+suffix+"@example.com" ||
		res.Owner.Password != opts.Password || res.Owner.Role != "owner" {
		t.Fatalf("owner = %+v", res.Owner)
	}
	if res.Project.ID != "prj_e2e_"+suffix+"_main" || res.Project.Status != "active" || res.Project.Name == "" {
		t.Fatalf("project = %+v", res.Project)
	}
	if res.ArchivedProject.Status != "archived" {
		t.Fatalf("archived project = %+v", res.ArchivedProject)
	}
	if res.APIKey.ID != "key_e2e_"+suffix+"_main" || !strings.HasPrefix(res.APIKey.Plaintext, "sk-") || len(res.APIKey.Plaintext) != 46 {
		t.Fatalf("api key = %+v", res.APIKey)
	}
	if res.APIKey.Last4 != res.APIKey.Plaintext[len(res.APIKey.Plaintext)-4:] {
		t.Fatalf("api key last4 mismatch: %+v", res.APIKey)
	}
	if res.Invitations.NewAccount.Token == "" || res.Invitations.NewAccount.Role != "developer" ||
		res.Invitations.NewAccount.Link != "http://127.0.0.1:3200/invite/"+res.Invitations.NewAccount.Token {
		t.Fatalf("new account invite = %+v", res.Invitations.NewAccount)
	}
	if res.Invitations.Expired.Email == "" || res.Invitations.Revoked.Email == "" ||
		res.Invitations.ExistingAccount.Email != res.Owner.Email || res.Invitations.ExistingAccount.Role != "admin" {
		t.Fatalf("invitations = %+v", res.Invitations)
	}

	// Verify the rows exist and are usable by the real auth flows.
	var orgName, orgStatus string
	if err := db.QueryRow(`SELECT name, status FROM organizations WHERE id = $1`, res.OrgID).Scan(&orgName, &orgStatus); err != nil || orgStatus != "active" {
		t.Fatalf("org row: %q %q %v", orgName, orgStatus, err)
	}
	var role, memStatus string
	if err := db.QueryRow(`SELECT role, status FROM memberships WHERE user_id = $1 AND org_id = $2`, res.Owner.ID, res.OrgID).Scan(&role, &memStatus); err != nil || role != "owner" || memStatus != "active" {
		t.Fatalf("owner membership: %q %q %v", role, memStatus, err)
	}
	// Owner is also a member of a second org (multi-org switcher) with admin role.
	var otherRole string
	if err := db.QueryRow(`SELECT role FROM memberships WHERE user_id = $1 AND org_id = $2`, res.Owner.ID, res.OtherOrgID).Scan(&otherRole); err != nil || otherRole != "admin" {
		t.Fatalf("other org membership: %q %v", otherRole, err)
	}
	// Password hash is a valid Argon2id hash of the configured password.
	var pwHash string
	if err := db.QueryRow(`SELECT password_hash FROM users WHERE user_id = $1`, res.Owner.ID).Scan(&pwHash); err != nil || !strings.HasPrefix(pwHash, "$argon2id$") {
		t.Fatalf("owner password hash = %q (%v)", pwHash, err)
	}
	// Invitation token stored as hash only and accepts a preview.
	var tokenHash string
	if err := db.QueryRow(`SELECT token_hash FROM invitations WHERE inv_id = $1`, res.Invitations.NewAccount.ID).Scan(&tokenHash); err != nil ||
		tokenHash != token.HashSecret(res.Invitations.NewAccount.Token) {
		t.Fatalf("invitation token hash = %q (%v)", tokenHash, err)
	}
	// Call records + usage aggregates seeded inside the current month.
	var callCount int
	if err := db.QueryRow(`SELECT count(*) FROM call_records WHERE org_id = $1 AND project_id = $2`, res.OrgID, res.Project.ID).Scan(&callCount); err != nil || callCount == 0 {
		t.Fatalf("call_records count = %d (%v)", callCount, err)
	}
	var aggCount int
	if err := db.QueryRow(`SELECT count(*) FROM usage_aggregates WHERE org_id = $1 AND project_id = $2`, res.OrgID, res.Project.ID).Scan(&aggCount); err != nil || aggCount == 0 {
		t.Fatalf("usage_aggregates count = %d (%v)", aggCount, err)
	}
	var eventCount int
	if err := db.QueryRow(`SELECT count(*) FROM usage_events WHERE org_id = $1 AND project_id = $2`, res.OrgID, res.Project.ID).Scan(&eventCount); err != nil || eventCount == 0 {
		t.Fatalf("usage_events count = %d (%v)", eventCount, err)
	}

	// Output JSON mirrors the result.
	b, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read seed output: %v", err)
	}
	var fileRes seed.Result
	if err := json.Unmarshal(b, &fileRes); err != nil {
		t.Fatalf("decode seed output: %v", err)
	}
	if fileRes.OrgID != res.OrgID || fileRes.Owner.Email != res.Owner.Email || fileRes.Invitations.NewAccount.Token != res.Invitations.NewAccount.Token {
		t.Fatalf("file result differs: %+v", fileRes)
	}

	// Idempotent: running again with the same suffix succeeds without duplicating rows.
	res2, err := seed.Run(context.Background(), opts)
	if err != nil {
		t.Fatalf("second seed.Run: %v", err)
	}
	if res2.OrgID != res.OrgID || res2.Invitations.NewAccount.Token != res.Invitations.NewAccount.Token {
		t.Fatalf("second run differs: %+v", res2)
	}
	var users int
	if err := db.QueryRow(`SELECT count(*) FROM users WHERE email LIKE $1`, "%-"+suffix+"@example.com").Scan(&users); err != nil || users != 2 {
		t.Fatalf("users after re-run = %d (%v), want 2", users, err)
	}
}

func TestRun_EmptySuffixGeneratesAUniqueSafeSuffix(t *testing.T) {
	t.Parallel()
	_, dsn := dbtest.TempDB(t)
	res, err := seed.Run(context.Background(), seed.Options{DatabaseURL: dsn})
	if err != nil {
		t.Fatalf("seed.Run: %v", err)
	}
	if !regexp.MustCompile(`^[a-z0-9]+$`).MatchString(res.Suffix) || len(res.Suffix) < 6 {
		t.Fatalf("generated suffix = %q", res.Suffix)
	}
	if res.Owner.Password == "" {
		t.Fatal("default password is empty")
	}
	if res.Invitations.NewAccount.Link != "/invite/"+res.Invitations.NewAccount.Token {
		t.Fatalf("link without site origin = %q", res.Invitations.NewAccount.Link)
	}
}

func TestEnsureDatabase_CreatesMissingDatabase(t *testing.T) {
	t.Parallel()
	base := dbtest.DatabaseURL()
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	name := "sass_seed_test_" + strings.ToLower(time.Now().UTC().Format("150405")) + "_" + regexp.MustCompile(`[^a-z0-9]`).ReplaceAllString(strings.ToLower(t.Name()), "")
	if len(name) > 50 {
		name = name[:50]
	}
	dsnURL := *u
	dsnURL.Path = "/" + name
	dsn := dsnURL.String()

	t.Cleanup(func() {
		admin, err := sql.Open("pgx", withPath(base, "/postgres"))
		if err != nil {
			return
		}
		defer admin.Close()
		_, _ = admin.Exec("DROP DATABASE IF EXISTS " + name + " WITH (FORCE)")
	})

	created, err := seed.EnsureDatabase(context.Background(), dsn)
	if err != nil {
		t.Fatalf("EnsureDatabase: %v", err)
	}
	if !created {
		t.Fatal("EnsureDatabase reported created=false for a missing database")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Ping(); err != nil {
		t.Fatalf("created database unreachable: %v", err)
	}

	created, err = seed.EnsureDatabase(context.Background(), dsn)
	if err != nil || created {
		t.Fatalf("EnsureDatabase(second) = (%v, %v), want (false, nil)", created, err)
	}
}

func withPath(dsn, path string) string {
	u, err := url.Parse(dsn)
	if err != nil {
		return dsn
	}
	u.Path = path
	return u.String()
}

func TestRun_RejectsMissingURLAndInvalidSuffix(t *testing.T) {
	t.Parallel()
	if _, err := seed.Run(context.Background(), seed.Options{}); err == nil {
		t.Fatal("Run without database URL succeeded")
	}
	_, dsn := dbtest.TempDB(t)
	if _, err := seed.Run(context.Background(), seed.Options{DatabaseURL: dsn, Suffix: "Bad Suffix!"}); err == nil {
		t.Fatal("Run with invalid suffix succeeded")
	}
}

func TestEnsureDatabase_RejectsNonIdentifierNames(t *testing.T) {
	t.Parallel()
	for _, dsn := range []string{
		"postgres://sass:sass@127.0.0.1:15432/?sslmode=disable",
		"postgres://sass:sass@127.0.0.1:15432/bad-name?sslmode=disable",
		"postgres://sass:sass@127.0.0.1:15432/Upper?sslmode=disable",
	} {
		if _, err := seed.EnsureDatabase(context.Background(), dsn); err == nil {
			t.Errorf("EnsureDatabase(%q) succeeded, want error", dsn)
		}
	}
}

func TestRun_UnreadableCatalogPathFails(t *testing.T) {
	t.Parallel()
	_, dsn := dbtest.TempDB(t)
	if _, err := seed.Run(context.Background(), seed.Options{
		DatabaseURL: dsn,
		Suffix:      "e2e_unit02",
		CatalogPath: filepath.Join(t.TempDir(), "missing.yaml"),
	}); err == nil {
		t.Fatal("Run with missing catalog path succeeded")
	}
}
