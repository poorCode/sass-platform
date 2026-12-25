package catalog_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/gateway/internal/catalog"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
)

func seedModels(t *testing.T, db *sql.DB) {
	t.Helper()
	rows := []struct {
		id, name, provider, routerID, status string
		created                              time.Time
	}{
		{"mdl_active", "gpt-x", "openai", "openai/gpt-x", "active", time.Unix(1730000000, 0).UTC()},
		{"mdl_dep", "embed-x", "internal", "internal/embed-x", "deprecated", time.Unix(1730000001, 0).UTC()},
		{"mdl_disabled", "off-x", "openai", "openai/off-x", "disabled", time.Unix(1730000002, 0).UTC()},
		{"mdl_retired", "old-x", "openai", "openai/old-x", "retired", time.Unix(1730000003, 0).UTC()},
	}
	for _, r := range rows {
		if _, err := db.Exec(`INSERT INTO models (id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens, status, created_at)
			VALUES ($1, $2, $3, $4, $5, 128000, 4096, $6, $7)`,
			r.id, r.name, r.provider, r.routerID, []string{"text"}, r.status, r.created); err != nil {
			t.Fatalf("seed model %s: %v", r.id, err)
		}
	}
}

// T-CAT-01 / T-GW-01: Resolve returns callable models (active, deprecated) and
// 404 model_not_found for disabled/retired/unknown; no snapshot → 503.
func TestSnapshot_Resolve(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	seedModels(t, db)
	s := catalog.NewSnapshotter(db)

	// Before Refresh the snapshot is empty: service_unavailable (503).
	if _, appErr := s.Resolve("gpt-x"); appErr == nil || appErr.Status != 503 || appErr.Code != "service_unavailable" {
		t.Fatalf("empty snapshot error = %v, want 503 service_unavailable", appErr)
	}

	if err := s.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if !s.Loaded() {
		t.Fatal("Loaded() = false after Refresh")
	}
	m, appErr := s.Resolve("gpt-x")
	if appErr != nil {
		t.Fatalf("Resolve(gpt-x): %v", appErr)
	}
	if m.ID != "mdl_active" || m.RouterModelID != "openai/gpt-x" || m.MaxOutputTokens != 4096 || m.ContextWindow != 128000 {
		t.Fatalf("resolved model = %+v", m)
	}
	if _, appErr := s.Resolve("embed-x"); appErr != nil {
		t.Fatalf("deprecated model must resolve: %v", appErr)
	}
	for _, name := range []string{"off-x", "old-x", "unknown"} {
		if _, appErr := s.Resolve(name); appErr == nil || appErr.Status != 404 || appErr.Code != "model_not_found" {
			t.Fatalf("Resolve(%q) = %v, want 404 model_not_found", name, appErr)
		}
	}
}

// T-CAT-01: List returns only active+deprecated models, ordered by model_name
// with desc default semantics at the caller, and cursor pagination.
func TestSnapshot_ListPagination(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	seedModels(t, db)
	s := catalog.NewSnapshotter(db)
	if err := s.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}

	// Ascending: embed-x, gpt-x (disabled/retired excluded).
	page, appErr := s.List(catalog.ListParams{Limit: 10, Desc: false})
	if appErr != nil {
		t.Fatal(appErr)
	}
	if len(page.Items) != 2 || page.Items[0].ModelName != "embed-x" || page.Items[1].ModelName != "gpt-x" || page.HasMore {
		t.Fatalf("asc page = %+v", page)
	}

	// Descending with limit 1: first page gpt-x, has_more true; after gpt-x
	// gives embed-x, has_more false.
	page, appErr = s.List(catalog.ListParams{Limit: 1, Desc: true})
	if appErr != nil {
		t.Fatal(appErr)
	}
	if len(page.Items) != 1 || page.Items[0].ModelName != "gpt-x" || !page.HasMore {
		t.Fatalf("desc first page = %+v", page)
	}
	page, appErr = s.List(catalog.ListParams{Limit: 1, Desc: true, After: "gpt-x"})
	if appErr != nil {
		t.Fatal(appErr)
	}
	if len(page.Items) != 1 || page.Items[0].ModelName != "embed-x" || page.HasMore {
		t.Fatalf("desc second page = %+v", page)
	}
	page, appErr = s.List(catalog.ListParams{Limit: 10, Desc: true, After: "embed-x"})
	if appErr != nil {
		t.Fatal(appErr)
	}
	if len(page.Items) != 0 || page.HasMore || page.Items == nil {
		t.Fatalf("after last = %+v", page)
	}

	// Cursor not in the list: position-based continuation.
	page, appErr = s.List(catalog.ListParams{Limit: 10, Desc: false, After: "a-unknown"})
	if appErr != nil {
		t.Fatal(appErr)
	}
	if len(page.Items) != 2 || page.Items[0].ModelName != "embed-x" {
		t.Fatalf("after unknown asc = %+v", page)
	}
}

// Refresh failure keeps the previous snapshot.
func TestSnapshot_RefreshFailureKeepsPrevious(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	seedModels(t, db)
	s := catalog.NewSnapshotter(db)
	if err := s.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	if err := s.Refresh(context.Background()); err == nil {
		t.Fatal("Refresh on closed DB returned nil error")
	}
	if _, appErr := s.Resolve("gpt-x"); appErr != nil {
		t.Fatalf("previous snapshot lost: %v", appErr)
	}
	if m, ok := s.ModelByID("mdl_active"); !ok || m.ModelName != "gpt-x" {
		t.Fatalf("ModelByID = %+v, %v", m, ok)
	}
}
