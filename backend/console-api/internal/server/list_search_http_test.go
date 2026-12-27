package server_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/rbac"
)

// GET /members, /invitations and /projects accept `?q=` (case-insensitive
// substring, wildcards escaped, composed with cursor pagination) over real
// HTTP.
func TestHTTP_ListSearchQProjectsMembersInvitations(t *testing.T) {
	e, _ := startServer(t)
	e.seedUser("usr_qa_1", "mem_qa_1", "alice-qa@example.com", rbac.RoleDeveloper)
	e.seedUser("usr_qa_2", "mem_qa_2", "bob_qa@example.com", rbac.RoleViewer)
	ownerCookies, ownerCSRF := e.login(e.email, e.pw)

	for _, name := range []string{"Prod-API", "prod-web", "staging"} {
		resp, body := e.doJSON(http.MethodPost, "/console/api/projects", map[string]string{"name": name}, ownerCookies, ownerCSRF)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create project %q = %d %s", name, resp.StatusCode, body)
		}
	}
	for _, email := range []string{"invite-alpha@example.com", "invite-beta@example.com"} {
		resp, body := e.doJSON(http.MethodPost, "/console/api/invitations", map[string]string{"email": email, "role": "viewer"}, ownerCookies, ownerCSRF)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create invitation %s = %d %s", email, resp.StatusCode, body)
		}
	}

	type listResp struct {
		Items      []map[string]any `json:"items"`
		NextCursor *string          `json:"next_cursor"`
	}
	get := func(path string) listResp {
		t.Helper()
		resp, body := e.doJSON(http.MethodGet, path, nil, ownerCookies, "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s = %d %s", path, resp.StatusCode, body)
		}
		var out listResp
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatalf("GET %s body = %s (%v)", path, body, err)
		}
		return out
	}

	projects := get("/console/api/projects?q=" + url.QueryEscape("PROD"))
	if len(projects.Items) != 2 {
		t.Fatalf("projects q=PROD = %+v", projects.Items)
	}
	for _, it := range projects.Items {
		if it["name"] != "Prod-API" && it["name"] != "prod-web" {
			t.Fatalf("unexpected project in search: %+v", it)
		}
	}
	// "%" is literal, not a wildcard.
	if p := get("/console/api/projects?q=" + url.QueryEscape("%")); len(p.Items) != 0 {
		t.Fatalf("projects q=%% = %+v, want none", p.Items)
	}

	members := get("/console/api/members?q=" + url.QueryEscape("ALICE"))
	if len(members.Items) != 1 || members.Items[0]["email"] != "alice-qa@example.com" {
		t.Fatalf("members q=ALICE = %+v", members.Items)
	}
	// "_" is literal: it matches bob_qa, not a "bobXqa" that does not exist.
	if m := get("/console/api/members?q=" + url.QueryEscape("bob_qa")); len(m.Items) != 1 || m.Items[0]["email"] != "bob_qa@example.com" {
		t.Fatalf("members q=bob_qa = %+v", m.Items)
	}

	invites := get("/console/api/invitations?q=" + url.QueryEscape("ALPHA"))
	if len(invites.Items) != 1 || invites.Items[0]["email"] != "invite-alpha@example.com" {
		t.Fatalf("invitations q=ALPHA = %+v", invites.Items)
	}
	// Search composes with cursor pagination.
	page1 := get("/console/api/invitations?q=invite-&limit=1")
	if len(page1.Items) != 1 || page1.NextCursor == nil {
		t.Fatalf("invitations q paged = %+v", page1)
	}
	page2 := get("/console/api/invitations?q=invite-&limit=1&cursor=" + url.QueryEscape(*page1.NextCursor))
	if len(page2.Items) != 1 || page2.Items[0]["email"] == page1.Items[0]["email"] || page2.NextCursor != nil {
		t.Fatalf("invitations q page2 = %+v", page2)
	}
}
