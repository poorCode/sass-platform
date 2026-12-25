package audit_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/audit"
	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	coreaudit "github.com/poorCode/sass-platform/backend/internal/audit"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
	"github.com/poorCode/sass-platform/backend/internal/tenant"
)

func TestListEvents_FiltersPaginationAndRBAC(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	svc := audit.NewService(db)
	org, otherOrg := "org_01AUDITTEST00000000000000001", "org_01AUDITTEST00000000000000002"
	now := time.Now().UTC().Truncate(time.Millisecond)
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO organizations (id, name) VALUES ($1, 'A'), ($2, 'B')`, []any{org, otherOrg}},
		{`INSERT INTO users (user_id, email, password_hash, status) VALUES ('usr_o', 'o@example.com', 'x', 'active'), ('usr_d', 'd@example.com', 'x', 'active'), ('usr_v', 'v@example.com', 'x', 'active')`, nil},
		{`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES
			('mem_o', 'usr_o', $1, $2, 'active'), ('mem_d', 'usr_d', $1, 'developer', 'active'), ('mem_v', 'usr_v', $1, 'viewer', 'active')`, []any{org, rbac.RoleOwner}},
	} {
		if _, err := db.Exec(q.sql, q.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	w := coreaudit.NewWriter(db)
	// Three events in the current org + one in another org.
	evs := []coreaudit.Event{
		{OrgID: org, Actor: "usr_o", Action: "project.created", TargetType: "project", TargetID: "prj_1",
			Before: map[string]any{"status": "active"}, After: map[string]any{"name": "p1", "status": "active", "secret": "drop"},
			IP: "203.0.113.10", UserAgent: "Mozilla/5.0", CreatedAt: now.Add(-2 * time.Hour)},
		{OrgID: org, Actor: "usr_o", Action: "api_key.renamed", TargetType: "api_key", TargetID: "key_1",
			After: map[string]any{"name": "renamed", "last4": "abcd"}, IP: "203.0.113.10", UserAgent: "UA2", CreatedAt: now.Add(-time.Hour)},
		{OrgID: org, Actor: "system", Action: "invitation.created", TargetType: "invitation", TargetID: "inv_1",
			After: map[string]any{"email": "a***@example.com", "role": "viewer"}, IP: "198.51.100.1", UserAgent: "UA3", CreatedAt: now},
		{OrgID: otherOrg, Actor: "usr_x", Action: "project.created", TargetType: "project", TargetID: "prj_other",
			After: map[string]any{"name": "other"}, IP: "192.0.2.1", UserAgent: "UA4", CreatedAt: now},
	}
	for _, ev := range evs {
		scope, _ := tenant.NewScope(ev.OrgID)
		if err := w.WriteTenant(context.Background(), scope, ev); err != nil {
			t.Fatalf("write audit: %v", err)
		}
	}

	// Owner: all 3 events in this org, newest first, whitelisted fields only.
	ownerSess := &auth.Session{UserID: "usr_o", CurrentOrgID: org, Role: rbac.RoleOwner}
	page, err := svc.ListEvents(context.Background(), ownerSess, audit.ListInput{})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 3 || page.NextCursor != nil {
		t.Fatalf("items = %d next=%v", len(page.Items), page.NextCursor)
	}
	if page.Items[0].TargetID != "inv_1" || page.Items[1].TargetID != "key_1" || page.Items[2].TargetID != "prj_1" {
		t.Fatalf("order = %s,%s,%s", page.Items[0].TargetID, page.Items[1].TargetID, page.Items[2].TargetID)
	}
	first := page.Items[2]
	if first.IP != "203.0.113.10" || first.UserAgent != "Mozilla/5.0" || first.Actor != "usr_o" {
		t.Fatalf("ip/ua/actor = %+v", first)
	}
	if _, leaked := first.After["secret"]; leaked {
		t.Fatalf("non-whitelisted key leaked: %v", first.After)
	}

	// Filters: action, actor, target ("type:id" and bare id), from/to.
	for _, tc := range []struct {
		name string
		in   audit.ListInput
		want []string
	}{
		{"action", audit.ListInput{Action: "api_key.renamed"}, []string{"key_1"}},
		{"actor system", audit.ListInput{Actor: "system"}, []string{"inv_1"}},
		{"target type:id", audit.ListInput{Target: "project:prj_1"}, []string{"prj_1"}},
		{"target id", audit.ListInput{Target: "key_1"}, []string{"key_1"}},
		{"from/to", audit.ListInput{From: now.Add(-90 * time.Minute).Format(time.RFC3339), To: now.Add(time.Minute).Format(time.RFC3339)}, []string{"inv_1", "key_1"}},
		{"no match", audit.ListInput{Action: "logout"}, nil},
	} {
		page, err := svc.ListEvents(context.Background(), ownerSess, tc.in)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if len(page.Items) != len(tc.want) {
			t.Errorf("%s: got %d items, want %d", tc.name, len(page.Items), len(tc.want))
			continue
		}
		for i, w := range tc.want {
			if page.Items[i].TargetID != w {
				t.Errorf("%s: item %d = %s, want %s", tc.name, i, page.Items[i].TargetID, w)
			}
		}
	}

	// Pagination: limit 2 -> next cursor -> remaining 1.
	p1, err := svc.ListEvents(context.Background(), ownerSess, audit.ListInput{Limit: 2})
	if err != nil || len(p1.Items) != 2 || p1.NextCursor == nil {
		t.Fatalf("p1 = %+v err=%v", p1, err)
	}
	p2, err := svc.ListEvents(context.Background(), ownerSess, audit.ListInput{Limit: 2, Cursor: *p1.NextCursor})
	if err != nil || len(p2.Items) != 1 || p2.NextCursor != nil || p2.Items[0].TargetID != "prj_1" {
		t.Fatalf("p2 = %+v err=%v", p2, err)
	}

	// Invalid inputs -> validation_failed.
	var aerr *apperror.Error
	for _, tc := range []struct {
		in    audit.ListInput
		param string
	}{
		{audit.ListInput{From: "2026-01-01T00:00:00+08:00"}, "from"},
		{audit.ListInput{From: now.Format(time.RFC3339), To: now.Add(-time.Hour).Format(time.RFC3339)}, "from"},
		{audit.ListInput{Cursor: "bad"}, "cursor"},
		{audit.ListInput{Limit: 101}, "limit"},
	} {
		_, err := svc.ListEvents(context.Background(), ownerSess, tc.in)
		if !errors.As(err, &aerr) || aerr.Code != "validation_failed" || aerr.Param == nil || *aerr.Param != tc.param {
			t.Errorf("invalid input %+v: err = %v, want validation_failed param=%s", tc.in, err, tc.param)
		}
	}

	// Admin may read; Developer and Viewer are 403 forbidden.
	adminSess := &auth.Session{UserID: "usr_a", CurrentOrgID: org, Role: rbac.RoleAdmin}
	if _, err := db.Exec(`INSERT INTO users (user_id, email, password_hash, status) VALUES ('usr_a', 'a@example.com', 'x', 'active')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ('mem_a', 'usr_a', $1, 'admin', 'active')`, org); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ListEvents(context.Background(), adminSess, audit.ListInput{}); err != nil {
		t.Fatalf("admin read failed: %v", err)
	}
	for _, s := range []*auth.Session{
		{UserID: "usr_d", CurrentOrgID: org, Role: rbac.RoleDeveloper},
		{UserID: "usr_v", CurrentOrgID: org, Role: rbac.RoleViewer},
	} {
		_, err := svc.ListEvents(context.Background(), s, audit.ListInput{})
		if !errors.As(err, &aerr) || aerr.Code != "forbidden" || aerr.Status != 403 {
			t.Errorf("role %s err = %v, want 403 forbidden", s.Role, err)
		}
	}
}
