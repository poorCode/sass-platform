package main

import (
	"bytes"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/dbtest"
)

func TestRunSeed_RequiresDatabaseURL(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	t.Setenv("TEST_DATABASE_URL", "")
	var stdout, stderr bytes.Buffer
	if code := runSeed(nil, &stdout, &stderr); code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if stderr.Len() == 0 {
		t.Fatal("expected an error message on stderr")
	}
}

func TestRunSeed_SeedsAndWritesResultFile(t *testing.T) {
	_, dsn := dbtest.TempDB(t)
	out := filepath.Join(t.TempDir(), "seed.json")
	var stdout, stderr bytes.Buffer
	code := runSeed([]string{
		"-database-url", dsn,
		"-suffix", "cli_unit",
		"-site-origin", "http://127.0.0.1:3200",
		"-out", out,
		"-catalog", "../../configs/models.yaml",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("runSeed exit = %d: %s", code, stderr.String())
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("read result: %v", err)
	}
	var res struct {
		OrgID string `json:"org_id"`
		Owner struct {
			Email string `json:"email"`
		} `json:"owner"`
		Invitations struct {
			NewAccount []struct {
				Link string `json:"link"`
			} `json:"new_account"`
		} `json:"invitations"`
	}
	if err := json.Unmarshal(b, &res); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if res.OrgID != "org_e2e_cli_unit" || res.Owner.Email != "owner-cli_unit@example.com" {
		t.Fatalf("result = %+v", res)
	}
	if len(res.Invitations.NewAccount) == 0 || !strings.HasPrefix(res.Invitations.NewAccount[0].Link, "http://127.0.0.1:3200/invite/") || len(res.Invitations.NewAccount[0].Link) == len("http://127.0.0.1:3200/invite/") {
		t.Fatalf("invite links = %+v", res.Invitations.NewAccount)
	}
	if stdout.Len() == 0 {
		t.Fatal("expected a summary on stdout")
	}
}

func TestRunDropE2EDB_RequiresDatabaseURL(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	t.Setenv("TEST_DATABASE_URL", "")
	var stdout, stderr bytes.Buffer
	if code := runDropE2EDB(nil, &stdout, &stderr); code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if stderr.Len() == 0 {
		t.Fatal("expected an error message on stderr")
	}
}

func TestRunDropE2EDB_DropsHarnessDatabase(t *testing.T) {
	_, dsn := dbtest.TempDB(t)
	// Point at a per-run E2E-named database (created from the temp DSN's url).
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/sass_platform_e2e_cli_unit"
	e2eDSN := u.String()
	// Create it via the seed path so it exists.
	var out bytes.Buffer
	if code := runSeed([]string{"-database-url", e2eDSN, "-suffix", "e2e_cli_unit", "-catalog", "../../configs/models.yaml"}, &out, &bytes.Buffer{}); code != 0 {
		t.Fatalf("runSeed exit = %d", code)
	}
	var stdout, stderr bytes.Buffer
	if code := runDropE2EDB([]string{"-database-url", e2eDSN}, &stdout, &stderr); code != 0 {
		t.Fatalf("runDropE2EDB exit = %d: %s", code, stderr.String())
	}
	if stdout.Len() == 0 {
		t.Fatal("expected a summary on stdout")
	}
}
