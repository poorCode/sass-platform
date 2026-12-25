package catalog_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/catalog"
	"github.com/poorCode/sass-platform/backend/internal/dbtest"
)

const sampleYAML = `
models:
  - model_name: gpt-x
    provider: openai
    router_model_id: openai/gpt-x
    modalities: [text]
    context_window: 128000
    max_output_tokens: 4096
    prices:
      - input_price: 1000000
        output_price: 2000000
        cache_read_price: 250000
        effective_from: 2026-01-01T00:00:00Z
      - input_price: 1500000
        output_price: 3000000
        effective_from: 2026-03-01T00:00:00Z
  - model_name: embed-x
    provider: internal
    router_model_id: internal/embed-x
    modalities: [embeddings]
    context_window: 8192
    max_output_tokens: 1
`

func TestSeed_ImportsCatalogAndWritesSystemAuditEvents(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	ctx := context.Background()

	entries, err := catalog.ParseYAML([]byte(sampleYAML))
	if err != nil {
		t.Fatalf("ParseYAML: %v", err)
	}

	res, err := catalog.Seed(ctx, db, entries)
	if err != nil {
		t.Fatalf("Seed: %v", err)
	}
	if res.ModelsCreated != 2 || res.PricesCreated != 2 {
		t.Fatalf("Seed result = %+v, want 2 models / 2 prices created", res)
	}

	// Models are stored with prefixed ULIDs, active status, and all fields.
	var id, provider, routerID, status, modalities string
	var contextWindow, maxOut int
	if err := db.QueryRow(`SELECT id, provider, router_model_id, array_to_string(modalities, ','), context_window, max_output_tokens, status
		FROM models WHERE model_name = 'gpt-x'`).Scan(&id, &provider, &routerID, &modalities, &contextWindow, &maxOut, &status); err != nil {
		t.Fatalf("query models: %v", err)
	}
	if !strings.HasPrefix(id, "mdl_") || len(id) != len("mdl_")+26 {
		t.Errorf("model id = %q, want mdl_ + 26-char ULID", id)
	}
	if provider != "openai" || routerID != "openai/gpt-x" || status != "active" {
		t.Errorf("model fields = (%q, %q, %q), want (openai, openai/gpt-x, active)", provider, routerID, status)
	}
	if modalities != "text" || contextWindow != 128000 || maxOut != 4096 {
		t.Errorf("model fields = (%v, %d, %d)", modalities, contextWindow, maxOut)
	}

	// Price versions are sorted and their half-open intervals are linked:
	// [2026-01-01, 2026-03-01) and [2026-03-01, NULL).
	rows, err := db.Query(`SELECT id, effective_from, effective_to, input_price, output_price, cache_read_price
		FROM model_prices WHERE model_id = $1 ORDER BY effective_from ASC`, id)
	if err != nil {
		t.Fatalf("query prices: %v", err)
	}
	defer rows.Close()
	var prices []struct {
		id        string
		from      time.Time
		to        *time.Time
		in, out   int64
		cacheRead *int64
	}
	for rows.Next() {
		var p struct {
			id        string
			from      time.Time
			to        *time.Time
			in, out   int64
			cacheRead *int64
		}
		if err := rows.Scan(&p.id, &p.from, &p.to, &p.in, &p.out, &p.cacheRead); err != nil {
			t.Fatal(err)
		}
		prices = append(prices, p)
	}
	if len(prices) != 2 {
		t.Fatalf("got %d price versions, want 2", len(prices))
	}
	if !strings.HasPrefix(prices[0].id, "mpx_") || !strings.HasPrefix(prices[1].id, "mpx_") {
		t.Errorf("price ids = %q, %q; want mpx_ prefix", prices[0].id, prices[1].id)
	}
	wantFrom1 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	wantFrom2 := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	if !prices[0].from.Equal(wantFrom1) || prices[0].to == nil || !prices[0].to.Equal(wantFrom2) {
		t.Errorf("price 1 interval = [%s, %v), want [%s, %s)", prices[0].from, prices[0].to, wantFrom1, wantFrom2)
	}
	if !prices[1].from.Equal(wantFrom2) || prices[1].to != nil {
		t.Errorf("price 2 interval = [%s, %v), want [%s, nil)", prices[1].from, prices[1].to, wantFrom2)
	}
	if prices[0].in != 1000000 || prices[0].out != 2000000 || prices[0].cacheRead == nil || *prices[0].cacheRead != 250000 {
		t.Errorf("price 1 values = %+v", prices[0])
	}

	// Every created model and price left a system-attributed ops_audit_events
	// row (docs/operations/audit-and-privacy.md §8: actor=system, no IP/UA,
	// `after` restricted to the model whitelist).
	rows2, err := db.Query(`SELECT action, target_type, target_id, actor, ip, user_agent, before, after
		FROM ops_audit_events ORDER BY created_at, action`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows2.Close()
	type auditRow struct {
		action, targetType, targetID, actor string
		ip, ua                              *string
		before, after                       []byte
	}
	var audits []auditRow
	for rows2.Next() {
		var a auditRow
		if err := rows2.Scan(&a.action, &a.targetType, &a.targetID, &a.actor, &a.ip, &a.ua, &a.before, &a.after); err != nil {
			t.Fatal(err)
		}
		audits = append(audits, a)
	}
	if len(audits) != 4 {
		t.Fatalf("got %d ops_audit_events, want 4 (2 models + 2 prices): %+v", len(audits), audits)
	}
	// Whitelisted keys per action (docs/operations/audit-and-privacy.md §1.3).
	allowedModelKeys := map[string]bool{
		"model_name": true, "provider": true, "router_model_id": true, "modalities": true,
		"context_window": true, "max_output_tokens": true, "status": true, "deprecated_at": true,
		"effective_from": true, "effective_to": true,
		"input_price": true, "output_price": true, "cache_read_price": true,
		"cache_write_price": true, "reasoning_price": true,
	}
	actions := map[string]int{}
	for _, a := range audits {
		actions[a.action]++
		if a.actor != "system" {
			t.Errorf("actor = %q, want system", a.actor)
		}
		if a.ip != nil || a.ua != nil {
			t.Errorf("seed-catalog audit must have no ip/user_agent, got %v/%v", a.ip, a.ua)
		}
		if a.before != nil {
			t.Errorf("seed-catalog %s must not set before, got %s", a.action, a.before)
		}
		var after map[string]any
		if err := json.Unmarshal(a.after, &after); err != nil {
			t.Fatalf("unmarshal after: %v", err)
		}
		for key := range after {
			if !allowedModelKeys[key] {
				t.Errorf("%s after has non-whitelisted key %q: %s", a.action, key, a.after)
			}
		}
		// No credential-shaped value may appear anywhere in the audit payload.
		raw := strings.ToLower(string(a.after))
		for _, banned := range []string{"sk-", "bearer ", "password", "authorization", "cookie", "api_key"} {
			if strings.Contains(raw, banned) {
				t.Errorf("after contains banned value %q: %s", banned, a.after)
			}
		}
	}
	if actions["model.created"] != 2 || actions["model.price_added"] != 2 {
		t.Errorf("audit actions = %v, want 2 model.created and 2 model.price_added", actions)
	}

	// model.created target is the model id and `after` holds the whitelisted fields.
	var createdAudit struct {
		targetID string
		after    map[string]any
	}
	for _, a := range audits {
		if a.action == "model.created" && a.targetID == id {
			createdAudit.targetID = a.targetID
			if err := json.Unmarshal(a.after, &createdAudit.after); err != nil {
				t.Fatalf("unmarshal after: %v", err)
			}
		}
	}
	if createdAudit.targetID == "" {
		t.Fatal("no model.created audit event targets the seeded model")
	}
	for _, key := range []string{"model_name", "provider", "router_model_id", "modalities", "context_window", "max_output_tokens", "status"} {
		if _, ok := createdAudit.after[key]; !ok {
			t.Errorf("model.created after missing %q: %v", key, createdAudit.after)
		}
	}
}

func TestSeed_IsIdempotentAndSkipsExistingModels(t *testing.T) {
	t.Parallel()
	db, _ := dbtest.TempDB(t)
	ctx := context.Background()

	entries, err := catalog.ParseYAML([]byte(sampleYAML))
	if err != nil {
		t.Fatalf("ParseYAML: %v", err)
	}
	if _, err := catalog.Seed(ctx, db, entries); err != nil {
		t.Fatalf("first Seed: %v", err)
	}

	// Second run is a no-op: no new models, prices or audit rows.
	res, err := catalog.Seed(ctx, db, entries)
	if err != nil {
		t.Fatalf("second Seed: %v", err)
	}
	if res.ModelsCreated != 0 || res.PricesCreated != 0 || res.ModelsSkipped != 2 {
		t.Fatalf("second Seed result = %+v, want 0 created and 2 skipped", res)
	}
	var modelCount, priceCount, auditCount int
	if err := db.QueryRow(`SELECT count(*) FROM models`).Scan(&modelCount); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT count(*) FROM model_prices`).Scan(&priceCount); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT count(*) FROM ops_audit_events`).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if modelCount != 2 || priceCount != 2 || auditCount != 4 {
		t.Fatalf("after second seed: models=%d prices=%d audits=%d, want 2/2/4", modelCount, priceCount, auditCount)
	}
}

func TestParseYAML_RejectsInvalidCatalog(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		yaml string
		want string // substring of the error
	}{
		{
			name: "empty models",
			yaml: `models: []`,
			want: "no models",
		},
		{
			name: "duplicate model name",
			yaml: `
models:
  - {model_name: a, provider: p, router_model_id: r, modalities: [text], context_window: 1, max_output_tokens: 1}
  - {model_name: a, provider: p, router_model_id: r, modalities: [text], context_window: 1, max_output_tokens: 1}`,
			want: "duplicate model_name",
		},
		{
			name: "missing model_name",
			yaml: `
models:
  - {provider: p, router_model_id: r, modalities: [text], context_window: 1, max_output_tokens: 1}`,
			want: "model_name",
		},
		{
			name: "non-positive context_window",
			yaml: `
models:
  - {model_name: a, provider: p, router_model_id: r, modalities: [text], context_window: 0, max_output_tokens: 1}`,
			want: "context_window",
		},
		{
			name: "empty modalities",
			yaml: `
models:
  - {model_name: a, provider: p, router_model_id: r, modalities: [], context_window: 1, max_output_tokens: 1}`,
			want: "modalities",
		},
		{
			name: "invalid status",
			yaml: `
models:
  - {model_name: a, provider: p, router_model_id: r, modalities: [text], context_window: 1, max_output_tokens: 1, status: bogus}`,
			want: "status",
		},
		{
			name: "overlapping price intervals",
			yaml: `
models:
  - model_name: a
    provider: p
    router_model_id: r
    modalities: [text]
    context_window: 1
    max_output_tokens: 1
    prices:
      - {input_price: 1, output_price: 1, effective_from: 2026-01-01T00:00:00Z, effective_to: 2026-06-01T00:00:00Z}
      - {input_price: 2, output_price: 2, effective_from: 2026-05-01T00:00:00Z}`,
			want: "overlap",
		},
		{
			name: "negative price",
			yaml: `
models:
  - model_name: a
    provider: p
    router_model_id: r
    modalities: [text]
    context_window: 1
    max_output_tokens: 1
    prices:
      - {input_price: -1, output_price: 1, effective_from: 2026-01-01T00:00:00Z}`,
			want: "input_price",
		},
		{
			name: "invalid yaml",
			yaml: "models: [",
			want: "parse catalog yaml",
		},
		{
			name: "missing provider",
			yaml: `
models:
  - {model_name: a, router_model_id: r, modalities: [text], context_window: 1, max_output_tokens: 1}`,
			want: "provider",
		},
		{
			name: "missing router_model_id",
			yaml: `
models:
  - {model_name: a, provider: p, modalities: [text], context_window: 1, max_output_tokens: 1}`,
			want: "router_model_id",
		},
		{
			name: "non-positive max_output_tokens",
			yaml: `
models:
  - {model_name: a, provider: p, router_model_id: r, modalities: [text], context_window: 1, max_output_tokens: 0}`,
			want: "max_output_tokens",
		},
		{
			name: "negative output_price",
			yaml: `
models:
  - model_name: a
    provider: p
    router_model_id: r
    modalities: [text]
    context_window: 1
    max_output_tokens: 1
    prices:
      - {input_price: 1, output_price: -1, effective_from: 2026-01-01T00:00:00Z}`,
			want: "output_price",
		},
		{
			name: "negative cache_read_price",
			yaml: `
models:
  - model_name: a
    provider: p
    router_model_id: r
    modalities: [text]
    context_window: 1
    max_output_tokens: 1
    prices:
      - {input_price: 1, output_price: 1, cache_read_price: -1, effective_from: 2026-01-01T00:00:00Z}`,
			want: "cache_read_price",
		},
		{
			name: "duplicate effective_from",
			yaml: `
models:
  - model_name: a
    provider: p
    router_model_id: r
    modalities: [text]
    context_window: 1
    max_output_tokens: 1
    prices:
      - {input_price: 1, output_price: 1, effective_from: 2026-01-01T00:00:00Z}
      - {input_price: 2, output_price: 2, effective_from: 2026-01-01T00:00:00Z}`,
			want: "duplicate price effective_from",
		},
		{
			name: "effective_to not after effective_from",
			yaml: `
models:
  - model_name: a
    provider: p
    router_model_id: r
    modalities: [text]
    context_window: 1
    max_output_tokens: 1
    prices:
      - {input_price: 1, output_price: 1, effective_from: 2026-01-01T00:00:00Z, effective_to: 2025-12-01T00:00:00Z}`,
			want: "effective_to must be after effective_from",
		},
		{
			name: "missing effective_from",
			yaml: `
models:
  - model_name: a
    provider: p
    router_model_id: r
    modalities: [text]
    context_window: 1
    max_output_tokens: 1
    prices:
      - {input_price: 1, output_price: 1}`,
			want: "effective_from",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := catalog.ParseYAML([]byte(tc.yaml))
			if err == nil {
				t.Fatalf("ParseYAML accepted invalid catalog, want error containing %q", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %q, want substring %q", err.Error(), tc.want)
			}
		})
	}
}

func TestLoadModelsYAML_ReadsTheRepositorySeedFile(t *testing.T) {
	t.Parallel()
	entries, err := catalog.LoadFile("../../../configs/models.yaml")
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	if len(entries) == 0 {
		t.Fatal("repository configs/models.yaml has no models")
	}
	for _, e := range entries {
		if e.ModelName == "" || e.Provider == "" || e.RouterModelID == "" || len(e.Modalities) == 0 {
			t.Errorf("incomplete entry in configs/models.yaml: %+v", e)
		}
		if len(e.Prices) == 0 {
			t.Errorf("model %q has no prices", e.ModelName)
		}
	}
}

func TestLoadFile_MissingFileReturnsError(t *testing.T) {
	t.Parallel()
	if _, err := catalog.LoadFile("/nonexistent/models.yaml"); err == nil || !strings.Contains(err.Error(), "read catalog seed") {
		t.Fatalf("LoadFile error = %v, want read catalog seed error", err)
	}
}
