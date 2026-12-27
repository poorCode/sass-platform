package catalog_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
	"github.com/poorCode/sass-platform/backend/console-api/internal/catalog"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/clock"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/rbac"
)

func TestListModels_ActiveAndDeprecatedWithCurrentPrice(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	svc := catalog.NewService(db, clock.NewFake(now))
	org := "org_01CATALOGTEST000000000000001"
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO organizations (id, name) VALUES ($1, 'A')`, []any{org}},
		{`INSERT INTO users (user_id, email, password_hash, status) VALUES ('usr_1', 'o@example.com', 'x', 'active')`, nil},
		{`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ('mem_1', 'usr_1', $1, $2, 'active')`, []any{org, rbac.RoleDeveloper}},
		{`INSERT INTO models (id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens, status, deprecated_at, created_at) VALUES
			('mdl_a', 'alpha', 'openai', 'router-alpha-secret', ARRAY['text','image'], 128000, 4096, 'active', NULL, $1),
			('mdl_b', 'beta', 'anthropic', 'router-beta-secret', ARRAY['text'], 200000, 8192, 'deprecated', $2, $1),
			('mdl_c', 'gamma', 'internal', 'router-gamma-secret', ARRAY['text'], 8000, 1000, 'disabled', NULL, $1),
			('mdl_d', 'delta', 'internal', 'router-delta-secret', ARRAY['text'], 8000, 1000, 'retired', NULL, $1)`,
			[]any{now.Add(-48 * time.Hour), now.Add(-24 * time.Hour)}},
		// alpha: old + current + future price; current must win.
		{`INSERT INTO model_prices (id, model_id, input_price, output_price, cache_read_price, effective_from, effective_to) VALUES
			('mpx_a1', 'mdl_a', 1, 2, NULL, $1, $2),
			('mpx_a2', 'mdl_a', 1000000, 2000000, 250000, $2, $3),
			('mpx_a3', 'mdl_a', 3, 4, NULL, $3, NULL)`,
			[]any{now.Add(-72 * time.Hour), now.Add(-12 * time.Hour), now.Add(time.Hour)}},
		// beta: only a future price -> no current price.
		{`INSERT INTO model_prices (id, model_id, input_price, output_price, effective_from) VALUES ('mpx_b1', 'mdl_b', 5, 6, $1)`, []any{now.Add(time.Hour)}},
	} {
		if _, err := db.Exec(q.sql, q.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	sess := &auth.Session{UserID: "usr_1", CurrentOrgID: org, Role: rbac.RoleDeveloper}
	page, err := svc.ListModels(context.Background(), sess, catalog.ListInput{})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 2 || page.NextCursor != nil {
		t.Fatalf("models = %+v", page)
	}
	if page.Items[0].ModelName != "alpha" || page.Items[0].Status != "active" {
		t.Fatalf("first = %+v", page.Items[0])
	}
	if len(page.Items[0].Modalities) != 2 || page.Items[0].Modalities[0] != "text" || page.Items[0].Modalities[1] != "image" {
		t.Fatalf("modalities = %v", page.Items[0].Modalities)
	}
	p := page.Items[0].Price
	if p == nil || p.InputPrice != 1000000 || p.OutputPrice != 2000000 || p.CacheReadPrice == nil || *p.CacheReadPrice != 250000 {
		t.Fatalf("alpha price = %+v", p)
	}
	if !p.EffectiveTo.Equal(now.Add(time.Hour)) {
		t.Fatalf("alpha effective_to = %v", p.EffectiveTo)
	}
	if page.Items[1].ModelName != "beta" || page.Items[1].Status != "deprecated" || page.Items[1].DeprecatedAt == nil || page.Items[1].Price != nil {
		t.Fatalf("second = %+v", page.Items[1])
	}

	// Cursor pagination: limit 1 -> next cursor; second page returns beta.
	p1, err := svc.ListModels(context.Background(), sess, catalog.ListInput{Limit: 1})
	if err != nil || len(p1.Items) != 1 || p1.NextCursor == nil {
		t.Fatalf("page1 = %+v err=%v", p1, err)
	}
	p2, err := svc.ListModels(context.Background(), sess, catalog.ListInput{Limit: 1, Cursor: *p1.NextCursor})
	if err != nil || len(p2.Items) != 1 || p2.Items[0].ModelName != "beta" || p2.NextCursor != nil {
		t.Fatalf("page2 = %+v err=%v", p2, err)
	}

	// Invalid cursor / limit -> validation_failed.
	_, err = svc.ListModels(context.Background(), sess, catalog.ListInput{Cursor: "not-a-cursor"})
	var aerr *apperror.Error
	if !errors.As(err, &aerr) || aerr.Code != "validation_failed" || aerr.Param == nil || *aerr.Param != "cursor" {
		t.Fatalf("bad cursor err = %v", err)
	}
	_, err = svc.ListModels(context.Background(), sess, catalog.ListInput{Limit: 101})
	if !errors.As(err, &aerr) || aerr.Code != "validation_failed" || aerr.Param == nil || *aerr.Param != "limit" {
		t.Fatalf("bad limit err = %v", err)
	}
}

func TestListModels_QSubstringCaseInsensitiveAndEscaped(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	svc := catalog.NewService(db, clock.NewFake(now))
	org := "org_01CATALOGTEST000000000000002"
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO organizations (id, name) VALUES ($1, 'A')`, []any{org}},
		{`INSERT INTO users (user_id, email, password_hash, status) VALUES ('usr_q', 'q@example.com', 'x', 'active')`, nil},
		{`INSERT INTO memberships (mem_id, user_id, org_id, role, status) VALUES ('mem_q', 'usr_q', $1, $2, 'active')`, []any{org, rbac.RoleDeveloper}},
		{`INSERT INTO models (id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens, status, created_at) VALUES
			('mdl_qa', 'GPT-4o', 'openai', 'r1', ARRAY['text'], 8000, 1000, 'active', $1),
			('mdl_qb', 'gpt-4o-mini', 'openai', 'r2', ARRAY['text'], 8000, 1000, 'deprecated', $1),
			('mdl_qc', 'claude_3', 'anthropic', 'r3', ARRAY['text'], 8000, 1000, 'active', $1),
			('mdl_qd', 'claudeX3', 'anthropic', 'r4', ARRAY['text'], 8000, 1000, 'active', $1),
			('mdl_qe', 'gpt-disabled', 'openai', 'r5', ARRAY['text'], 8000, 1000, 'disabled', $1)`,
			[]any{now}},
	} {
		if _, err := db.Exec(q.sql, q.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	sess := &auth.Session{UserID: "usr_q", CurrentOrgID: org, Role: rbac.RoleDeveloper}

	// Case-insensitive substring, ordered by model_name; non-callable hidden.
	page, err := svc.ListModels(context.Background(), sess, catalog.ListInput{Q: "GPT"})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 2 || page.Items[0].ModelName != "GPT-4o" || page.Items[1].ModelName != "gpt-4o-mini" {
		t.Fatalf("q=GPT items = %+v", page.Items)
	}
	// "_" matches literally (not claudeX3).
	page, err = svc.ListModels(context.Background(), sess, catalog.ListInput{Q: "claude_3"})
	if err != nil || len(page.Items) != 1 || page.Items[0].ModelName != "claude_3" {
		t.Fatalf("q=claude_3 items = %+v err=%v", page, err)
	}
	// Search composes with the name-ordered cursor.
	first, err := svc.ListModels(context.Background(), sess, catalog.ListInput{Q: "claude", Limit: 1})
	if err != nil || len(first.Items) != 1 || first.NextCursor == nil || first.Items[0].ModelName != "claudeX3" {
		t.Fatalf("q page1 = %+v err=%v", first, err)
	}
	second, err := svc.ListModels(context.Background(), sess, catalog.ListInput{Q: "claude", Limit: 1, Cursor: *first.NextCursor})
	if err != nil || len(second.Items) != 1 || second.Items[0].ModelName != "claude_3" || second.NextCursor != nil {
		t.Fatalf("q page2 = %+v err=%v", second, err)
	}
	page, err = svc.ListModels(context.Background(), sess, catalog.ListInput{Q: "no-such-model"})
	if err != nil || len(page.Items) != 0 || page.Items == nil || page.NextCursor != nil {
		t.Fatalf("no-match q = %+v err=%v", page, err)
	}
}
