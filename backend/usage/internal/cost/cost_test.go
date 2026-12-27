package cost_test

import (
	"context"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/ptcalc"
	"github.com/poorCode/sass-platform/backend/usage/internal/cost"
)

func ts(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

func i64(v int64) *int64 { return &v }

// T-MT-09: price version matched by event time in the half-open interval
// [effective_from, effective_to); integer micro-units.
func TestCompute_MatchesHalfOpenInterval(t *testing.T) {
	// Two price versions: $1/1M in (1,000,000 micro), $2/1M out (2,000,000)
	// before 2026-06-01; $3/1M in, $4/1M out from 2026-06-01 on.
	prices := []cost.Price{
		{InputPrice: 1_000_000, OutputPrice: 2_000_000, CacheReadPrice: i64(500_000),
			EffectiveFrom: ts("2026-01-01T00:00:00Z"), EffectiveTo: ptr(ts("2026-06-01T00:00:00Z"))},
		{InputPrice: 3_000_000, OutputPrice: 4_000_000, CacheReadPrice: i64(1_500_000),
			EffectiveFrom: ts("2026-06-01T00:00:00Z")},
	}
	ev := cost.Event{InputTokens: 2_000_000, OutputTokens: 1_000_000, CacheReadTokens: 500_000}

	c := ev
	c.EventTime = ts("2026-05-31T23:59:59Z")
	got, ok := cost.Compute(prices, c)
	if !ok {
		t.Fatal("no price matched before boundary")
	}
	// 2*1.0 + 1*2.0 + 0.5*0.5 = 4.25 USD = 4,250,000 micro.
	if got != 4_250_000 {
		t.Fatalf("before boundary = %d micro, want 4,250,000", got)
	}

	c.EventTime = ts("2026-06-01T00:00:00Z") // boundary belongs to the new version
	got, ok = cost.Compute(prices, c)
	if !ok {
		t.Fatal("no price matched at boundary")
	}
	// 2*3.0 + 1*4.0 + 0.5*1.5 = 10.75 USD = 10,750,000 micro.
	if got != 10_750_000 {
		t.Fatalf("at boundary = %d micro, want 10,750,000", got)
	}
}

func TestCompute_NoPriceForTime(t *testing.T) {
	prices := []cost.Price{{InputPrice: 1, OutputPrice: 1, EffectiveFrom: ts("2026-06-01T00:00:00Z")}}
	if _, ok := cost.Compute(prices, cost.Event{EventTime: ts("2026-01-01T00:00:00Z")}); ok {
		t.Fatal("expected no match before first effective_from")
	}
	if _, ok := cost.Compute(nil, cost.Event{EventTime: time.Now()}); ok {
		t.Fatal("expected no match with no prices")
	}
}

// Integer micro-units: no floating point; fractional micro-units round to
// nearest (half up), and small token counts scale exactly per 1M.
func TestCompute_RoundingAndExactness(t *testing.T) {
	prices := []cost.Price{{InputPrice: 1_000_000, OutputPrice: 0, EffectiveFrom: ts("2026-01-01T00:00:00Z")}}
	cases := []struct {
		tokens int64
		want   int64
	}{
		{1, 1},                 // 1 token at $1/1M = 1 micro
		{3, 3},                 // 3 micro
		{0, 0},                 //
		{1_000_000, 1_000_000}, // $1 = 1,000,000 micro
	}
	for _, tc := range cases {
		got, ok := cost.Compute(prices, cost.Event{InputTokens: tc.tokens, EventTime: ts("2026-03-01T00:00:00Z")})
		if !ok || got != tc.want {
			t.Errorf("tokens %d: got %d (ok %v), want %d", tc.tokens, got, ok, tc.want)
		}
	}
	// Price of 333,333 micro per 1M token: 3 tokens => 0.999999 micro -> 1.
	p333 := []cost.Price{{InputPrice: 333_333, EffectiveFrom: ts("2026-01-01T00:00:00Z")}}
	got, ok := cost.Compute(p333, cost.Event{InputTokens: 3, EventTime: ts("2026-03-01T00:00:00Z")})
	if !ok || got != 1 {
		t.Fatalf("p333 3 tokens = %d (ok %v), want 1 (half-up)", got, ok)
	}
	// 1 token at 333,333 micro -> 0.333333 micro -> 0.
	got, _ = cost.Compute(p333, cost.Event{InputTokens: 1, EventTime: ts("2026-03-01T00:00:00Z")})
	if got != 0 {
		t.Fatalf("p333 1 token = %d, want 0", got)
	}
	// Large token counts do not overflow int64: 1e9 input at $10/1M = $10,000
	// (1e10 micro) + 5e8 output at $20/1M = $10,000 (1e10 micro).
	big := []cost.Price{{InputPrice: 10_000_000, OutputPrice: 20_000_000, EffectiveFrom: ts("2026-01-01T00:00:00Z")}}
	got, _ = cost.Compute(big, cost.Event{InputTokens: 1_000_000_000, OutputTokens: 500_000_000, EventTime: ts("2026-03-01T00:00:00Z")})
	if got != 20_000_000_000 {
		t.Fatalf("big = %d, want 20,000,000,000", got)
	}
}

func TestCompute_NilCacheReadPriceUsesZero(t *testing.T) {
	prices := []cost.Price{{InputPrice: 1_000_000, OutputPrice: 1_000_000, EffectiveFrom: ts("2026-01-01T00:00:00Z")}}
	got, ok := cost.Compute(prices, cost.Event{InputTokens: 1000, CacheReadTokens: 5000, EventTime: ts("2026-03-01T00:00:00Z")})
	if !ok || got != 1000 {
		t.Fatalf("got = %d (ok %v), want 1000 (cache_read unpriced -> 0)", got, ok)
	}
}

func ptr[T any](v T) *T { return &v }

// T-PQ-10: the query-time cost (cost.Compute) and the usage_costs pt ledger
// snapshot (ptcalc.EventPT) share the same per-component half-up rounding rule
// and agree for every combination of token counts and prices.
func TestCompute_MatchesPTLedgerRoundingConsistency(t *testing.T) {
	prices := []cost.Price{
		{InputPrice: 333_333, OutputPrice: 777_777, CacheReadPrice: i64(123_457),
			EffectiveFrom: ts("2026-01-01T00:00:00Z")},
	}
	p := ptcalc.UsagePrices{Input: 333_333, Output: 777_777, CacheRead: i64(123_457)}
	for _, tok := range [][3]int64{
		{1, 1, 1},
		{3, 1, 0},
		{1_000_000, 0, 0},
		{1_234_567, 765_432, 999_999},
		{1, 0, 1_000_000},
	} {
		want, ok := cost.Compute(prices, cost.Event{
			InputTokens: tok[0], OutputTokens: tok[1], CacheReadTokens: tok[2],
			EventTime: ts("2026-03-01T00:00:00Z"),
		})
		if !ok {
			t.Fatal("price did not match")
		}
		list, _ := ptcalc.EventPT(p, tok[0], tok[1], tok[2], ptcalc.DefaultMultiplierMicro)
		if list != want {
			t.Errorf("tokens %v: list cost %d != cost.Compute %d", tok, list, want)
		}
	}
}

// T-MT-09 integration: prices loaded from model_prices (half-open intervals
// maintained by the catalog) compute cost using event time; UsageEvent stores
// no money column.
func TestComputeForEvent_LoadsModelPricesFromPG(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	ctx := context.Background()
	if _, err := db.Exec(`INSERT INTO models (id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens, status)
		VALUES ('mdl_cost', 'gpt-cost', 'openai', 'openai/gpt-cost', '{text}', 128000, 4096, 'active')`); err != nil {
		t.Fatal(err)
	}
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO model_prices (id, model_id, input_price, output_price, cache_read_price, effective_from, effective_to)
			VALUES ('mpr_1', 'mdl_cost', 500000, 1000000, 100000, '2026-01-01T00:00:00Z', '2026-06-01T00:00:00Z')`, nil},
		{`INSERT INTO model_prices (id, model_id, input_price, output_price, cache_read_price, effective_from, effective_to)
			VALUES ('mpr_2', 'mdl_cost', 1000000, 2000000, 200000, '2026-06-01T00:00:00Z', NULL)`, nil},
	} {
		if _, err := db.Exec(q.sql, q.args...); err != nil {
			t.Fatalf("seed price: %v", err)
		}
	}
	got, ok, err := cost.ComputeForEvent(ctx, db, "mdl_cost", cost.Event{
		InputTokens: 1_000_000, OutputTokens: 1_000_000, CacheReadTokens: 1_000_000,
		EventTime: ts("2026-05-15T00:00:00Z"),
	})
	if err != nil || !ok {
		t.Fatalf("ComputeForEvent: %v (ok %v)", err, ok)
	}
	// 0.5 + 1.0 + 0.1 = 1.6 USD = 1,600,000 micro.
	if got != 1_600_000 {
		t.Fatalf("cost = %d, want 1,600,000", got)
	}
	got, ok, err = cost.ComputeForEvent(ctx, db, "mdl_cost", cost.Event{
		InputTokens: 1_000_000, EventTime: ts("2026-06-01T00:00:00Z"),
	})
	if err != nil || !ok || got != 1_000_000 {
		t.Fatalf("boundary cost = %d ok=%v err=%v, want 1,000,000", got, ok, err)
	}
	// UsageEvent has no money column (metAUD: no amount in the metering schema).
	var cols int
	if err := db.QueryRow(`SELECT count(*) FROM information_schema.columns
		WHERE table_name = 'usage_events' AND (column_name ILIKE '%cost%' OR column_name ILIKE '%price%' OR column_name ILIKE '%amount%')`).Scan(&cols); err != nil {
		t.Fatal(err)
	}
	if cols != 0 {
		t.Fatalf("usage_events has %d money-like columns, want 0", cols)
	}
}
