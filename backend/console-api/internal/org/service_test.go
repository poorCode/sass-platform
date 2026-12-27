package org_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/org"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/poorCode/sass-platform/backend/internal/partition"
	"github.com/poorCode/sass-platform/backend/internal/password"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
)

const (
	testOrgID   = "org_01ORGTESTSERVICE00000000001"
	otherOrgID  = "org_01ORGTESTSERVICE00000000002"
	ownerUserID = "usr_owner01"
	ownerMemID  = "mem_owner01"
	testPW      = "correct-horse-battery"
)

type fixture struct {
	t      *testing.T
	db     *sql.DB
	clk    *clock.Fake
	svc    *org.Service
	now    time.Time
	suffix string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db, _ := dbtest.TempDB(t)
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	seedAuditPartitions(t, db, now)
	f := &fixture{
		t:      t,
		db:     db,
		clk:    clock.NewFake(now),
		now:    now,
		suffix: strings.ToLower(ids.Real("t_")),
	}
	f.svc = org.NewService(db, dbtest.Redis(t), f.clk, org.Config{SiteOrigin: "https://console.example.com"})
	f.mustExec(`INSERT INTO organizations (id, name, status, created_at) VALUES ($1, 'Acme', 'active', $2), ($3, 'Other', 'active', $2)`,
		testOrgID, now, otherOrgID)
	f.addUser(ownerUserID, "owner-"+f.suffix+"@example.com", testPW, nil)
	f.addMembership(ownerMemID, ownerUserID, testOrgID, rbac.RoleOwner)
	return f
}

func (f *fixture) mustExec(q string, args ...any) {
	f.t.Helper()
	if _, err := f.db.Exec(q, args...); err != nil {
		f.t.Fatalf("exec %q: %v", q, err)
	}
}

func (f *fixture) addUser(userID, email, pw string, lastLogin *time.Time) {
	f.t.Helper()
	hash, err := password.Hash(pw)
	if err != nil {
		f.t.Fatal(err)
	}
	var ll any
	if lastLogin != nil {
		ll = *lastLogin
	}
	f.mustExec(`INSERT INTO users (user_id, email, password_hash, status, last_login_at) VALUES ($1, $2, $3, 'active', $4)`,
		userID, email, hash, ll)
}

func (f *fixture) addMembership(memID, userID, orgID, role string) {
	f.t.Helper()
	f.mustExec(`INSERT INTO memberships (mem_id, user_id, org_id, role, status, joined_at) VALUES ($1, $2, $3, $4, 'active', $5)`,
		memID, userID, orgID, role, f.now)
}

func (f *fixture) addMember(memID, email, role string) string {
	f.t.Helper()
	userID := "usr_" + memID
	f.addUser(userID, email, testPW, nil)
	f.addMembership(memID, userID, testOrgID, role)
	return userID
}

func (f *fixture) sess(userID, role string) *auth.Session {
	return &auth.Session{UserID: userID, CurrentOrgID: testOrgID, Role: role, Email: "actor-" + f.suffix + "@example.com"}
}

func wantAppErr(t *testing.T, err error, status int, code string) *apperror.Error {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error %d %s, got nil", status, code)
	}
	var appErr *apperror.Error
	if !errors.As(err, &appErr) {
		t.Fatalf("err = %v (%T), want *apperror.Error", err, err)
	}
	if appErr.Status != status || appErr.Code != code {
		t.Fatalf("err = %d %q (%q), want %d %q", appErr.Status, appErr.Code, appErr.Message, status, code)
	}
	return appErr
}

type auditRow struct {
	Action     string
	Actor      string
	TargetType string
	TargetID   string
	Before     map[string]any
	After      map[string]any
	IP         string
	UserAgent  string
}

func (f *fixture) auditRows(orgID string) []auditRow {
	f.t.Helper()
	rows, err := f.db.Query(`SELECT action, actor, target_type, target_id, before, after, coalesce(ip, ''), coalesce(user_agent, '')
		FROM audit_events WHERE org_id = $1 ORDER BY created_at ASC`, orgID)
	if err != nil {
		f.t.Fatalf("query audit: %v", err)
	}
	defer rows.Close()
	var out []auditRow
	for rows.Next() {
		var r auditRow
		var before, after sql.NullString
		if err := rows.Scan(&r.Action, &r.Actor, &r.TargetType, &r.TargetID, &before, &after, &r.IP, &r.UserAgent); err != nil {
			f.t.Fatal(err)
		}
		if before.Valid {
			if err := json.Unmarshal([]byte(before.String), &r.Before); err != nil {
				f.t.Fatal(err)
			}
		}
		if after.Valid {
			if err := json.Unmarshal([]byte(after.String), &r.After); err != nil {
				f.t.Fatal(err)
			}
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		f.t.Fatal(err)
	}
	return out
}

func (f *fixture) lastAudit(orgID, action string) auditRow {
	f.t.Helper()
	rows := f.auditRows(orgID)
	for i := len(rows) - 1; i >= 0; i-- {
		if rows[i].Action == action {
			return rows[i]
		}
	}
	f.t.Fatalf("no audit event %q in %+v", action, rows)
	return auditRow{}
}

// ---------------------------------------------------------------------------
// GET /org and PATCH /org
// ---------------------------------------------------------------------------

func TestGetOrg_ReturnsCurrentOrg(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	got, err := f.svc.GetOrg(context.Background(), f.sess(ownerUserID, rbac.RoleOwner))
	if err != nil {
		t.Fatalf("GetOrg: %v", err)
	}
	if got.ID != testOrgID || got.Name != "Acme" || got.Status != "active" || !got.CreatedAt.Equal(f.now) {
		t.Fatalf("GetOrg = %+v", got)
	}
}

func TestRenameOrg_UpdatesAndAudits(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	sess := f.sess(ownerUserID, rbac.RoleOwner)
	got, err := f.svc.RenameOrg(context.Background(), sess, org.RenameOrgInput{
		Name: "  Acme Corp  ", IP: "203.0.113.10", UserAgent: "ua-1",
	})
	if err != nil {
		t.Fatalf("RenameOrg: %v", err)
	}
	if got.Name != "Acme Corp" || got.ID != testOrgID || got.Status != "active" {
		t.Fatalf("RenameOrg = %+v", got)
	}
	var name string
	if err := f.db.QueryRow(`SELECT name FROM organizations WHERE id = $1`, testOrgID).Scan(&name); err != nil || name != "Acme Corp" {
		t.Fatalf("db name = %q (err %v)", name, err)
	}
	ev := f.lastAudit(testOrgID, "org.renamed")
	if ev.Actor != ownerUserID || ev.TargetType != "organization" || ev.TargetID != testOrgID || ev.IP != "203.0.113.10" || ev.UserAgent != "ua-1" {
		t.Fatalf("audit row = %+v", ev)
	}
	if ev.Before["name"] != "Acme" || ev.Before["status"] != "active" || ev.After["name"] != "Acme Corp" || ev.After["status"] != "active" {
		t.Fatalf("audit before/after = %+v / %+v", ev.Before, ev.After)
	}
	if len(ev.Before) != 2 || len(ev.After) != 2 {
		t.Fatalf("audit before/after keys not whitelisted: %+v / %+v", ev.Before, ev.After)
	}
}

func TestRenameOrg_RequiresOrgManageRoleAndName(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	for _, role := range []string{rbac.RoleDeveloper, rbac.RoleViewer} {
		memID := "mem_" + role
		userID := f.addMember(memID, role+"-"+f.suffix+"@example.com", role)
		_, err := f.svc.RenameOrg(ctx, f.sess(userID, role), org.RenameOrgInput{Name: "Nope"})
		wantAppErr(t, err, 403, "forbidden")
	}
	_, err := f.svc.RenameOrg(ctx, f.sess(ownerUserID, rbac.RoleOwner), org.RenameOrgInput{Name: "   "})
	e := wantAppErr(t, err, 400, "validation_failed")
	if e.Param == nil || *e.Param != "name" {
		t.Fatalf("param = %v, want name", e.Param)
	}
	if len(f.auditRows(testOrgID)) != 0 {
		t.Fatal("failed rename produced audit rows")
	}
}

func TestAdminCanRenameOrg(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	adminID := f.addMember("mem_admin", "admin-"+f.suffix+"@example.com", rbac.RoleAdmin)
	got, err := f.svc.RenameOrg(context.Background(), f.sess(adminID, rbac.RoleAdmin), org.RenameOrgInput{Name: "Renamed"})
	if err != nil || got.Name != "Renamed" {
		t.Fatalf("RenameOrg as admin = %+v, %v", got, err)
	}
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
