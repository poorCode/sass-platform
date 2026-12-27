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

	_ "github.com/jackc/pgx/v5/stdlib"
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
	if res.SecondProject.ID != "prj_e2e_"+suffix+"_second" || res.SecondProject.Status != "active" {
		t.Fatalf("second project = %+v", res.SecondProject)
	}
	var activeInOrder []string
	rows, err := db.Query(`SELECT id FROM projects WHERE org_id = $1 AND status = 'active' ORDER BY created_at ASC, id ASC`, res.OrgID)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		activeInOrder = append(activeInOrder, id)
	}
	_ = rows.Close()
	if len(activeInOrder) != 2 || activeInOrder[0] != res.Project.ID || activeInOrder[1] != res.SecondProject.ID {
		t.Fatalf("active projects in creation order = %v, want [%s %s]", activeInOrder, res.Project.ID, res.SecondProject.ID)
	}
	if res.APIKey.ID != "key_e2e_"+suffix+"_main" || !strings.HasPrefix(res.APIKey.Plaintext, "sk-") || len(res.APIKey.Plaintext) != 46 {
		t.Fatalf("api key = %+v", res.APIKey)
	}
	if res.APIKey.Last4 != res.APIKey.Plaintext[len(res.APIKey.Plaintext)-4:] {
		t.Fatalf("api key last4 mismatch: %+v", res.APIKey)
	}
	if len(res.Invitations.NewAccount) != seed.TokenSlots || len(res.Invitations.ExistingAccount) != seed.TokenSlots {
		t.Fatalf("token slots = %d/%d, want %d", len(res.Invitations.NewAccount), len(res.Invitations.ExistingAccount), seed.TokenSlots)
	}
	newInv := res.Invitations.NewAccount[0]
	if newInv.Token == "" || newInv.Role != "developer" ||
		newInv.Link != "http://127.0.0.1:3200/invite/"+newInv.Token || newInv.Email != "invitee-"+suffix+"-0@example.com" {
		t.Fatalf("new account invite = %+v", newInv)
	}
	existingInv := res.Invitations.ExistingAccount[0]
	if existingInv.Email != "existing-"+suffix+"-0@example.com" || existingInv.Role != "admin" || existingInv.User == nil || existingInv.User.Email != existingInv.Email {
		t.Fatalf("existing account invite = %+v", existingInv)
	}
	if res.Invitations.Expired.Email == "" || res.Invitations.Revoked.Email == "" || res.Invitations.Accepted.Status != "accepted" {
		t.Fatalf("invitations = %+v", res.Invitations)
	}
	if len(res.ResetTokens.Valid) != seed.TokenSlots || res.ResetTokens.Expired == "" || res.ResetTokens.Used == "" ||
		res.ResetTokens.NewPassword != seed.RotatedPassword {
		t.Fatalf("reset tokens = %+v", res.ResetTokens)
	}
	if res.LoginLockEmail != "lock-"+suffix+"@example.com" || res.ResetUser.Email != "reset-"+suffix+"@example.com" {
		t.Fatalf("lock/reset identities = %q %+v", res.LoginLockEmail, res.ResetUser)
	}
	var switcherRoles int
	if err := db.QueryRow(`SELECT count(*) FROM memberships WHERE user_id = $1 AND status = 'active'`, res.Switcher.ID).Scan(&switcherRoles); err != nil || switcherRoles != 2 {
		t.Fatalf("switcher memberships = %d (%v), want 2", switcherRoles, err)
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
	// The existing-account invitee has an active account in the second org.
	var existingRole string
	if err := db.QueryRow(`SELECT role FROM memberships WHERE user_id = $1 AND org_id = $2`, existingInv.User.ID, res.OtherOrgID).Scan(&existingRole); err != nil || existingRole != "developer" {
		t.Fatalf("existing invitee membership: %q %v", existingRole, err)
	}
	// Password hash is a valid Argon2id hash of the configured password.
	var pwHash string
	if err := db.QueryRow(`SELECT password_hash FROM users WHERE user_id = $1`, res.Owner.ID).Scan(&pwHash); err != nil || !strings.HasPrefix(pwHash, "$argon2id$") {
		t.Fatalf("owner password hash = %q (%v)", pwHash, err)
	}
	// Ops admin row is seeded in ops_users (isolated from tenant users) with an
	// Argon2id hash; per-slot ops target users are active viewers in the main org.
	var opsEmail, opsHash, opsStatus string
	if err := db.QueryRow(`SELECT email, password_hash, status FROM ops_users WHERE ops_user_id = $1`, res.OpsAdmin.ID).Scan(&opsEmail, &opsHash, &opsStatus); err != nil ||
		opsEmail != res.OpsAdmin.Email || !strings.HasPrefix(opsHash, "$argon2id$") || opsStatus != "active" {
		t.Fatalf("ops admin row = %q %q %q (%v)", opsEmail, opsHash, opsStatus, err)
	}
	if len(res.OpsUsers) != seed.TokenSlots || res.OpsUsers[0].Email != "ops-target-"+suffix+"-0@example.com" {
		t.Fatalf("ops target users = %+v", res.OpsUsers)
	}
	var opsTargetRole string
	if err := db.QueryRow(`SELECT role FROM memberships WHERE user_id = $1 AND org_id = $2`, res.OpsUsers[0].ID, res.OrgID).Scan(&opsTargetRole); err != nil || opsTargetRole != "viewer" {
		t.Fatalf("ops target membership: %q (%v)", opsTargetRole, err)
	}
	if len(res.OpsOrgs) != seed.TokenSlots || len(res.OpsProjects) != seed.TokenSlots {
		t.Fatalf("ops orgs/projects = %d/%d, want %d", len(res.OpsOrgs), len(res.OpsProjects), seed.TokenSlots)
	}
	var opsOrgStatus string
	if err := db.QueryRow(`SELECT status FROM organizations WHERE id = $1`, res.OpsOrgs[0].ID).Scan(&opsOrgStatus); err != nil || opsOrgStatus != "active" {
		t.Fatalf("ops org row: %q (%v)", opsOrgStatus, err)
	}
	var opsProjOrg string
	if err := db.QueryRow(`SELECT org_id FROM projects WHERE id = $1`, res.OpsProjects[0].ID).Scan(&opsProjOrg); err != nil || opsProjOrg != res.OpsOrgs[0].ID {
		t.Fatalf("ops project org: %q (%v)", opsProjOrg, err)
	}
	// Invitation and reset token hashes are stored as hashes only.
	var tokenHash string
	if err := db.QueryRow(`SELECT token_hash FROM invitations WHERE inv_id = $1`, newInv.ID).Scan(&tokenHash); err != nil ||
		tokenHash != token.HashSecret(newInv.Token) {
		t.Fatalf("invitation token hash = %q (%v)", tokenHash, err)
	}
	if err := db.QueryRow(`SELECT token_hash FROM password_reset_tokens WHERE token_id = $1`, "prt_e2e_"+suffix+"_valid_0").Scan(&tokenHash); err != nil ||
		tokenHash != token.HashSecret(res.ResetTokens.Valid[0]) {
		t.Fatalf("reset token hash = %q (%v)", tokenHash, err)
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
	if fileRes.OrgID != res.OrgID || fileRes.Owner.Email != res.Owner.Email || fileRes.Invitations.NewAccount[0].Token != newInv.Token {
		t.Fatalf("file result differs: %+v", fileRes)
	}

	// Idempotent: running again with the same suffix succeeds without duplicating rows.
	res2, err := seed.Run(context.Background(), opts)
	if err != nil {
		t.Fatalf("second seed.Run: %v", err)
	}
	if res2.OrgID != res.OrgID || res2.Invitations.NewAccount[0].Token != newInv.Token {
		t.Fatalf("second run differs: %+v", res2)
	}
	var users int
	// owner, admin, developer, viewer, reset, switcher + TokenSlots
	// existing-account invitees + TokenSlots ops target users + 4*ConsoleSlots
	// console users (owner, member, fresh-org owner and console switcher per slot).
	wantUsers := 6 + 2*seed.TokenSlots + 4*seed.ConsoleSlots
	if err := db.QueryRow(`SELECT count(*) FROM users WHERE email LIKE $1 OR email LIKE $2`, "%-"+suffix+"-%@example.com", "%-"+suffix+"@example.com").Scan(&users); err != nil || users != wantUsers {
		t.Fatalf("users after re-run = %d (%v), want %d", users, err, wantUsers)
	}

	// Console business-page fixtures: extra key states, recent call records
	// (detail / estimated / preflight rejection), recent aggregates and the
	// key audit row.
	if res.DisabledKey == nil || res.RevokedKey == nil {
		t.Fatalf("extra keys = %+v / %+v", res.DisabledKey, res.RevokedKey)
	}
	var keyStatus string
	if err := db.QueryRow(`SELECT status FROM api_keys WHERE key_id = $1`, res.DisabledKey.ID).Scan(&keyStatus); err != nil || keyStatus != "disabled" {
		t.Fatalf("disabled key status = %q (%v)", keyStatus, err)
	}
	if err := db.QueryRow(`SELECT status FROM api_keys WHERE key_id = $1`, res.RevokedKey.ID).Scan(&keyStatus); err != nil || keyStatus != "revoked" {
		t.Fatalf("revoked key status = %q (%v)", keyStatus, err)
	}
	var detailMetered bool
	var detailTTFT int
	if err := db.QueryRow(`SELECT metered, ttft_ms FROM call_records WHERE request_id = $1`, res.DetailRequestID).Scan(&detailMetered, &detailTTFT); err != nil || !detailMetered || detailTTFT <= 0 {
		t.Fatalf("detail record metered=%v ttft=%d (%v)", detailMetered, detailTTFT, err)
	}
	var estNote string
	var estStatus string
	if err := db.QueryRow(`SELECT usage_note FROM call_records WHERE request_id = $1`, res.EstimatedRequestID).Scan(&estNote); err != nil || estNote != "usage_missing_interrupted" {
		t.Fatalf("estimated record usage_note = %q (%v)", estNote, err)
	}
	if err := db.QueryRow(`SELECT status FROM usage_events WHERE request_id = $1`, res.EstimatedRequestID).Scan(&estStatus); err != nil || estStatus != "interrupted" {
		t.Fatalf("estimated usage event status = %q (%v)", estStatus, err)
	}
	var errNote string
	if err := db.QueryRow(`SELECT usage_note FROM call_records WHERE request_id = $1`, res.ErrorDetailRequestID).Scan(&errNote); err != nil || errNote != "preflight_rejected" {
		t.Fatalf("error detail record usage_note = %q (%v)", errNote, err)
	}
	var errEvents int
	if err := db.QueryRow(`SELECT count(*) FROM usage_events WHERE request_id = $1`, res.ErrorDetailRequestID).Scan(&errEvents); err != nil || errEvents != 0 {
		t.Fatalf("error detail usage events = %d (%v), want 0", errEvents, err)
	}
	if len(res.RecentErrorRequestIDs) != 3 || res.UnknownRequestID == "" {
		t.Fatalf("recent error ids = %v, unknown = %q", res.RecentErrorRequestIDs, res.UnknownRequestID)
	}
	var unknown int
	if err := db.QueryRow(`SELECT count(*) FROM call_records WHERE request_id = $1`, res.UnknownRequestID).Scan(&unknown); err != nil || unknown != 0 {
		t.Fatalf("unknown request id rows = %d (%v)", unknown, err)
	}
	var keyAudit int
	if err := db.QueryRow(`SELECT count(*) FROM audit_events WHERE org_id = $1 AND target_type = 'api_key' AND target_id = $2`, res.OrgID, res.APIKey.ID).Scan(&keyAudit); err != nil || keyAudit != 1 {
		t.Fatalf("key audit rows = %d (%v)", keyAudit, err)
	}
	if len(res.ConsoleOrgs) != seed.ConsoleSlots {
		t.Fatalf("console orgs = %d, want %d", len(res.ConsoleOrgs), seed.ConsoleSlots)
	}
	// Owner + Viewer member + the console switcher (admin).
	var consoleMembers int
	if err := db.QueryRow(`SELECT count(*) FROM memberships WHERE org_id = $1 AND status = 'active'`, res.ConsoleOrgs[0].ID).Scan(&consoleMembers); err != nil || consoleMembers != 3 {
		t.Fatalf("console org members = %d (%v), want 3", consoleMembers, err)
	}
	if res.ConsoleOrgs[0].Project.ID == "" || res.ConsoleOrgs[0].APIKey.Plaintext == "" {
		t.Fatalf("console org project/key = %+v / %+v", res.ConsoleOrgs[0].Project, res.ConsoleOrgs[0].APIKey)
	}
	var consoleKeyProject string
	if err := db.QueryRow(`SELECT project_id FROM api_keys WHERE key_id = $1`, res.ConsoleOrgs[0].APIKey.ID).Scan(&consoleKeyProject); err != nil || consoleKeyProject != res.ConsoleOrgs[0].Project.ID {
		t.Fatalf("console key project = %q (%v)", consoleKeyProject, err)
	}
	var emptyProjectKeys, freshProjects int
	if err := db.QueryRow(`SELECT count(*) FROM api_keys WHERE project_id = $1 AND deleted_at IS NULL`, res.ConsoleOrgs[0].EmptyProject.ID).Scan(&emptyProjectKeys); err != nil || emptyProjectKeys != 0 {
		t.Fatalf("console empty project keys = %d (%v)", emptyProjectKeys, err)
	}
	if err := db.QueryRow(`SELECT count(*) FROM projects WHERE org_id = $1 AND deleted_at IS NULL`, res.ConsoleOrgs[0].FreshOrgID).Scan(&freshProjects); err != nil || freshProjects != 0 {
		t.Fatalf("fresh org projects = %d (%v)", freshProjects, err)
	}
	// /models page fixtures: embed-x is non-budget, claude-x discounted, gpt-x list price.
	for name, wantMult := range map[string]int64{"embed-x": 0, "claude-x": 1500000, "gpt-x": 1000000} {
		var got int64
		if err := db.QueryRow(`SELECT pt_multiplier_micro FROM models WHERE model_name = $1`, name).Scan(&got); err != nil || got != wantMult {
			t.Fatalf("model %s pt_multiplier_micro = %d (%v), want %d", name, got, err, wantMult)
		}
	}
	var recentAgg int
	if err := db.QueryRow(`SELECT count(*) FROM usage_aggregates WHERE org_id = $1 AND bucket_start >= $2`, res.OrgID, time.Now().UTC().Add(-48*time.Hour)).Scan(&recentAgg); err != nil || recentAgg == 0 {
		t.Fatalf("recent usage aggregates = %d (%v)", recentAgg, err)
	}
	// Console org Owners carry a deterministic 42.5 pt personal usage footprint
	// (30 + 12.5 pt) in the current UTC month for the /personal quota card and
	// /members 个人额度 column E2E fixtures.
	var ownerPT int64
	if err := db.QueryRow(`SELECT coalesce(sum(pt_micro), 0) FROM usage_costs WHERE org_id = $1 AND user_id = $2`,
		res.ConsoleOrgs[0].ID, res.ConsoleOrgs[0].Owner.ID).Scan(&ownerPT); err != nil || ownerPT != 42_500_000 {
		t.Fatalf("console org owner personal pt = %d (%v), want 42500000", ownerPT, err)
	}
	// Every slot of test index PersonalUsageSlotIndex (the /personal usage-view
	// fixtures) carries a Viewer member with 3 requests / 3,700 tokens / 6 pt
	// across gpt-x and claude-x in the current UTC month, plus an owner noise
	// row that must stay invisible to the viewer's own-data query.
	firstViewSlot := seed.PersonalUsageSlotIndex * seed.SlotsPerTest
	lastViewSlot := firstViewSlot + seed.SlotsPerTest
	if lastViewSlot > len(res.ConsoleOrgs) {
		lastViewSlot = len(res.ConsoleOrgs)
	}
	if firstViewSlot >= lastViewSlot {
		t.Fatalf("no console org slots for personal usage views (slots=%d)", len(res.ConsoleOrgs))
	}
	for slot := firstViewSlot; slot < lastViewSlot; slot++ {
		viewOrg := res.ConsoleOrgs[slot]
		var viewerPT, ownerNoisePT int64
		if err := db.QueryRow(`SELECT coalesce(sum(pt_micro), 0) FROM usage_costs WHERE org_id = $1 AND user_id = $2`,
			viewOrg.ID, viewOrg.Member.ID).Scan(&viewerPT); err != nil || viewerPT != 6_000_000 {
			t.Fatalf("console slot %d viewer personal pt = %d (%v), want 6000000", slot, viewerPT, err)
		}
		if err := db.QueryRow(`SELECT coalesce(sum(pt_micro), 0) FROM usage_costs WHERE org_id = $1 AND user_id = $2`,
			viewOrg.ID, viewOrg.Owner.ID).Scan(&ownerNoisePT); err != nil || ownerNoisePT != 42_500_000+99_000_000 {
			t.Fatalf("console slot %d owner noise pt = %d (%v), want 141500000", slot, ownerNoisePT, err)
		}
		var viewerReqs, viewerTokens, viewerModels int64
		if err := db.QueryRow(`SELECT coalesce(sum(requests), 0)::bigint, coalesce(sum(total_tokens), 0)::bigint,
			count(DISTINCT model_id)::bigint FROM usage_aggregates WHERE org_id = $1 AND user_id = $2 AND granularity = 'day'`,
			viewOrg.ID, viewOrg.Member.ID).Scan(&viewerReqs, &viewerTokens, &viewerModels); err != nil ||
			viewerReqs != 3 || viewerTokens != 3700 || viewerModels != 2 {
			t.Fatalf("console slot %d viewer day aggregates = %d req / %d tokens / %d models (%v), want 3/3700/2", slot, viewerReqs, viewerTokens, viewerModels, err)
		}
		// The viewer's hour buckets for the 今天 default view: 3 requests /
		// 3,700 tokens / 6.0 pt across the current hour and the hour before.
		var hourReqs, hourTokens, hourPT int64
		if err := db.QueryRow(`SELECT coalesce(sum(requests), 0)::bigint, coalesce(sum(total_tokens), 0)::bigint
			FROM usage_aggregates WHERE org_id = $1 AND user_id = $2 AND granularity = 'hour'`,
			viewOrg.ID, viewOrg.Member.ID).Scan(&hourReqs, &hourTokens); err != nil || hourReqs != 3 || hourTokens != 3700 {
			t.Fatalf("console slot %d viewer hour aggregates = %d req / %d tokens (%v), want 3/3700", slot, hourReqs, hourTokens, err)
		}
		// The「今天」window is the viewer's local day (Asia/Shanghai midnight).
		localNow := time.Now().UTC().Add(8 * time.Hour)
		localDayStart := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, time.UTC).Add(-8 * time.Hour)
		if err := db.QueryRow(`SELECT coalesce(sum(pt_micro), 0) FROM usage_costs WHERE org_id = $1 AND user_id = $2 AND event_time >= $3`,
			viewOrg.ID, viewOrg.Member.ID, localDayStart).Scan(&hourPT); err != nil || hourPT != 6_000_000 {
			t.Fatalf("console slot %d viewer today pt = %d (%v), want 6000000", slot, hourPT, err)
		}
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
	if res.Invitations.NewAccount[0].Link != "/invite/"+res.Invitations.NewAccount[0].Token {
		t.Fatalf("link without site origin = %q", res.Invitations.NewAccount[0].Link)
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

// Review A16: the test-only seed command refuses production-like environments
// and non-local databases (unless SEED_ALLOW=1 overrides the host check).
func TestCheckEnvironment_RefusesProductionAndRemoteHosts(t *testing.T) {
	env := func(kv map[string]string) func(string) string {
		return func(k string) string { return kv[k] }
	}
	// Local DSNs allowed by default (localhost, 127.0.0.1, ::1).
	for _, dsn := range []string{
		"postgres://sass:sass@127.0.0.1:15432/sass_platform_e2e_4100?sslmode=disable",
		"postgres://sass:sass@localhost:5432/db?sslmode=disable",
		"postgres://sass:sass@[::1]:5432/db?sslmode=disable",
	} {
		if err := seed.CheckEnvironment(dsn, env(nil)); err != nil {
			t.Errorf("CheckEnvironment(%q, local) = %v, want nil", dsn, err)
		}
	}
	// Non-local host refused unless SEED_ALLOW=1.
	remote := "postgres://sass:sass@db.internal:5432/sass_platform?sslmode=disable"
	if err := seed.CheckEnvironment(remote, env(nil)); err == nil {
		t.Error("CheckEnvironment(remote host) = nil, want refusal")
	}
	if err := seed.CheckEnvironment(remote, env(map[string]string{seed.SeedAllowEnv: "1"})); err != nil {
		t.Errorf("CheckEnvironment(remote host, SEED_ALLOW=1) = %v, want nil", err)
	}
	// APP_ENV/ENV production always refused, even on localhost and with SEED_ALLOW.
	for _, kv := range []map[string]string{
		{"APP_ENV": "production"},
		{"APP_ENV": "PROD"},
		{"ENV": "prod"},
		{"APP_ENV": "production", seed.SeedAllowEnv: "1"},
	} {
		if err := seed.CheckEnvironment("postgres://sass:sass@127.0.0.1:15432/x", env(kv)); err == nil {
			t.Errorf("CheckEnvironment with %v = nil, want refusal", kv)
		}
	}
	// Non-production env names are fine.
	for _, kv := range []map[string]string{{"APP_ENV": "test"}, {"ENV": "staging"}} {
		if err := seed.CheckEnvironment("postgres://sass:sass@127.0.0.1:15432/x", env(kv)); err != nil {
			t.Errorf("CheckEnvironment with %v = %v, want nil", kv, err)
		}
	}
}

// Run refuses a production-like environment (and a remote host without
// SEED_ALLOW=1) before touching the database.
func TestRun_RefusesProductionEnvironment(t *testing.T) {
	t.Setenv("APP_ENV", "production")
	t.Setenv("SEED_ALLOW", "")
	_, err := seed.Run(context.Background(), seed.Options{DatabaseURL: "postgres://sass:sass@127.0.0.1:1/unused"})
	if err == nil || !strings.Contains(err.Error(), "production") {
		t.Fatalf("Run with APP_ENV=production = %v, want refusal", err)
	}
	t.Setenv("APP_ENV", "")
	_, err = seed.Run(context.Background(), seed.Options{DatabaseURL: "postgres://sass:sass@db.internal:5432/x"})
	if err == nil || !strings.Contains(err.Error(), "non-local") {
		t.Fatalf("Run with remote DSN = %v, want refusal", err)
	}
}

// DropE2EDatabase drops only a per-run sass_platform_e2e_* database, refuses
// other names, and tolerates a missing database. (The env-dependent refusals
// live in TestDropE2EDatabase_RefusesProductionAndRemote because t.Setenv is
// incompatible with t.Parallel.)
func TestDropE2EDatabase_DropsOnlyE2EDatabases(t *testing.T) {
	t.Parallel()
	// A DSN pointing at a database that matches the E2E prefix: dropped.
	base := dbtest.DatabaseURL()
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + seed.E2EDatabasePrefix + "unitdrop"
	dsn := u.String()
	if _, err := seed.EnsureDatabase(context.Background(), dsn); err != nil {
		t.Fatalf("EnsureDatabase: %v", err)
	}
	if err := seed.DropE2EDatabase(context.Background(), dsn); err != nil {
		t.Fatalf("DropE2EDatabase: %v", err)
	}
	// Second call: the database is gone; not an error.
	if err := seed.DropE2EDatabase(context.Background(), dsn); err != nil {
		t.Fatalf("DropE2EDatabase(missing): %v", err)
	}
	// Dropping it really removed it.
	adminURL := *u
	adminURL.Path = "/postgres"
	admin, err := sql.Open("pgx", adminURL.String())
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	var exists bool
	if err := admin.QueryRow(`SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)`, seed.E2EDatabasePrefix+"unitdrop").Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Fatal("E2E database still exists after DropE2EDatabase")
	}

	// Refuses any name without the E2E prefix (e.g. the shared test database).
	for _, name := range []string{"sass_platform_test_v1", "postgres", "sass_tmp_abc"} {
		bad := *u
		bad.Path = "/" + name
		if err := seed.DropE2EDatabase(context.Background(), bad.String()); err == nil {
			t.Errorf("DropE2EDatabase(%q) = nil, want refusal", name)
		}
	}
}

// DropE2EDatabase applies the same environment guards as CheckEnvironment:
// a remote host is refused unless SEED_ALLOW=1, and a production environment
// is always refused before it reaches the database.
func TestDropE2EDatabase_RefusesProductionAndRemote(t *testing.T) {
	remote := "postgres://sass:sass@db.internal:5432/" + seed.E2EDatabasePrefix + "x"
	t.Setenv("APP_ENV", "")
	t.Setenv("SEED_ALLOW", "")
	if err := seed.DropE2EDatabase(context.Background(), remote); err == nil || !strings.Contains(err.Error(), "non-local") {
		t.Fatalf("DropE2EDatabase(remote host) = %v, want refusal", err)
	}
	local := "postgres://sass:sass@127.0.0.1:15432/" + seed.E2EDatabasePrefix + "x"
	t.Setenv("APP_ENV", "production")
	if err := seed.DropE2EDatabase(context.Background(), local); err == nil || !strings.Contains(err.Error(), "production") {
		t.Fatalf("DropE2EDatabase(APP_ENV=production) = %v, want refusal", err)
	}
}
