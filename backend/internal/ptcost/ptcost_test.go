package ptcost_test

import (
	"context"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/ptcalc"
	"github.com/poorCode/sass-platform/backend/internal/ptcost"
)

func ts(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

func i64(v int64) *int64 { return &v }

func version(id string, input, output int64, cacheRead *int64, from time.Time, to *time.Time) *ptcost.Version {
	return &ptcost.Version{
		ID: id,
		Price: ptcost.Price{
			InputPrice:     input,
			OutputPrice:    output,
			CacheReadPrice: cacheRead,
		},
		EffectiveFrom: from,
		EffectiveTo:   to,
	}
}

// T-MT-09: the price version is matched by event time in the half-open
// interval [effective_from, effective_to); integer micro-units.
func TestPriceVersionAt_MatchesHalfOpenInterval(t *testing.T) {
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
	before, ok, err := ptcost.PriceVersionAt(ctx, db, "mdl_cost", ts("2026-05-15T00:00:00Z"))
	if err != nil || !ok {
		t.Fatalf("PriceVersionAt(before): %v (ok %v)", err, ok)
	}
	if before.ID != "mpr_1" || before.InputPrice != 500000 || before.OutputPrice != 1000000 {
		t.Fatalf("before version = %+v", before)
	}
	if before.CacheReadPrice == nil || *before.CacheReadPrice != 100000 {
		t.Fatalf("before cache read = %v, want 100000", before.CacheReadPrice)
	}
	// 0.5 + 1.0 + 0.1 = 1.6 USD = 1,600,000 micro list cost.
	list, _ := before.Snapshot(ptcalc.DefaultMultiplierMicro).Ledger(1_000_000, 1_000_000, 1_000_000)
	if list != 1_600_000 {
		t.Fatalf("before list cost = %d, want 1,600,000", list)
	}

	// The boundary belongs to the new version (effective_to is exclusive).
	at, ok, err := ptcost.PriceVersionAt(ctx, db, "mdl_cost", ts("2026-06-01T00:00:00Z"))
	if err != nil || !ok || at.ID != "mpr_2" || at.InputPrice != 1000000 {
		t.Fatalf("at boundary = %+v ok=%v err=%v, want mpr_2 1000000", at, ok, err)
	}
	if at.EffectiveTo != nil {
		t.Errorf("open-ended version effective_to = %v, want nil", at.EffectiveTo)
	}
	list, _ = at.Snapshot(ptcalc.DefaultMultiplierMicro).Ledger(1_000_000, 0, 0)
	if list != 1_000_000 {
		t.Fatalf("boundary list cost = %d, want 1,000,000", list)
	}
	// No version covers a time before the first effective_from.
	if _, ok, err := ptcost.PriceVersionAt(ctx, db, "mdl_cost", ts("2025-01-01T00:00:00Z")); err != nil || ok {
		t.Fatalf("before first version = ok %v err %v, want miss", ok, err)
	}
}

// T-MT-09: prices may be unsorted; the half-open interval selects the version
// and a gap yields no match.
func TestVersion_SnapshotLedger(t *testing.T) {
	oldV := version("old", 1_000_000, 2_000_000, i64(500_000),
		ts("2026-01-01T00:00:00Z"), ptr(ts("2026-06-01T00:00:00Z")))
	newV := version("new", 3_000_000, 4_000_000, i64(1_500_000),
		ts("2026-06-01T00:00:00Z"), nil)

	// 2M in, 1M out, 0.5M cache read at old: 2*1 + 1*2 + 0.5*0.5 = 4.25 USD.
	list, pt := oldV.Snapshot(ptcalc.DefaultMultiplierMicro).Ledger(2_000_000, 1_000_000, 500_000)
	if list != 4_250_000 || pt != 4_250_000 {
		t.Fatalf("old ledger = %d/%d, want 4,250,000/4,250,000 at multiplier 1", list, pt)
	}
	// New version with multiplier 1.5: 2*3 + 1*4 + 0.5*1.5 = 10.75 USD; pt = 16.125 USD.
	list, pt = newV.Snapshot(1_500_000).Ledger(2_000_000, 1_000_000, 500_000)
	if list != 10_750_000 || pt != 16_125_000 {
		t.Fatalf("new ledger = %d/%d, want 10,750,000/16,125,000", list, pt)
	}
	// A nil version (no price covers the request time) yields 0/0.
	list, pt = (*ptcost.Version)(nil).Snapshot(1_500_000).Ledger(1_000_000, 1_000_000, 0)
	if list != 0 || pt != 0 {
		t.Fatalf("nil version ledger = %d/%d, want 0/0", list, pt)
	}
}

// T-PQ-10: rounding is per component (half-up) and the snapshot agrees with
// the ptcalc rule for every token combination.
func TestVersion_SnapshotRoundingMatchesPTCalc(t *testing.T) {
	v := version("r", 333_333, 777_777, i64(123_457), ts("2026-01-01T00:00:00Z"), nil)
	p := ptcalc.UsagePrices{Input: 333_333, Output: 777_777, CacheRead: i64(123_457)}
	for _, tok := range [][3]int64{
		{1, 1, 1},
		{3, 1, 0},
		{1_000_000, 0, 0},
		{1_234_567, 765_432, 999_999},
		{1, 0, 1_000_000},
	} {
		list, pt := v.Snapshot(1_500_000).Ledger(tok[0], tok[1], tok[2])
		wantList, wantPT := ptcalc.EventPT(p, tok[0], tok[1], tok[2], 1_500_000)
		if list != wantList || pt != wantPT {
			t.Errorf("tokens %v: ledger %d/%d != ptcalc %d/%d", tok, list, pt, wantList, wantPT)
		}
	}
	// Cache read unpriced (nil) contributes 0.
	nilCache := version("nc", 1_000_000, 1_000_000, nil, ts("2026-01-01T00:00:00Z"), nil)
	list, _ := nilCache.Snapshot(ptcalc.DefaultMultiplierMicro).Ledger(1000, 0, 5000)
	if list != 1000 {
		t.Fatalf("nil cache read list cost = %d, want 1000", list)
	}
}

// T-PQ-10: ReservePT, ActualPT and Ledger all derive from one Snapshot; the
// reservation uses the same rounding rule as the ledger event pt, and a zero
// multiplier (不扣预算模型) yields 0 pt everywhere while the list cost stays.
func TestSnapshot_ReserveActualLedgerAndNonBudget(t *testing.T) {
	v := version("v", 1_000_000, 2_000_000, nil, ts("2026-01-01T00:00:00Z"), nil)
	snap := v.Snapshot(1_500_000)
	if !snap.UsesPersonalQuota() {
		t.Fatal("UsesPersonalQuota() = false, want true for multiplier > 0")
	}
	// Reserve: input 100 + output min(64, 4096)@$2 = 100*1 + 64*2 = 228 list; pt = 342.
	if got := snap.ReservePT(100, 64, 4096); got != 342 {
		t.Errorf("ReservePT = %d, want 342", got)
	}
	// Unspecified max_completion_tokens uses the model output limit.
	if got := snap.ReservePT(100, 0, 4096); got != ptcalc.ReservePT(ptcalc.UsagePrices{Input: 1_000_000, Output: 2_000_000}, 100, 0, 4096, 1_500_000) {
		t.Errorf("ReservePT(default) = %d, differs from ptcalc.ReservePT", got)
	}
	// Actual: 10 in + 5 out = 20 list; pt = 30.
	if got := snap.ActualPT(10, 5, 0); got != 30 {
		t.Errorf("ActualPT = %d, want 30", got)
	}
	list, pt := snap.Ledger(10, 5, 0)
	if list != 20 || pt != 30 {
		t.Errorf("Ledger = %d/%d, want 20/30", list, pt)
	}
	mult := snap.MultiplierSnapshot()
	if mult == nil || *mult != 1_500_000 {
		t.Errorf("MultiplierSnapshot = %v, want 1500000", mult)
	}

	// 不扣预算模型 (pt 倍率 = 0): skips the personal dimension, 0 pt everywhere,
	// list cost still reported.
	free := v.Snapshot(0)
	if free.UsesPersonalQuota() {
		t.Error("UsesPersonalQuota() = true for multiplier 0")
	}
	if got := free.ReservePT(100, 64, 4096); got != 0 {
		t.Errorf("ReservePT(0 multiplier) = %d, want 0", got)
	}
	if got := free.ActualPT(1_000_000, 1_000_000, 0); got != 0 {
		t.Errorf("ActualPT(0 multiplier) = %d, want 0", got)
	}
	if list, pt := free.Ledger(1_000_000, 1_000_000, 0); list != 3_000_000 || pt != 0 {
		t.Errorf("Ledger(0 multiplier) = %d/%d, want 3000000/0", list, pt)
	}
	if mult := free.MultiplierSnapshot(); mult == nil || *mult != 0 {
		t.Errorf("MultiplierSnapshot(0) = %v, want 0", mult)
	}
}

// No price version (nil *Version): the snapshot has no price, reservation and
// actual pt are 0, and it still counts as consuming personal budget when the
// multiplier is positive (a 0 reservation still checks quota 0 / exhausted).
func TestSnapshot_NoPriceVersion(t *testing.T) {
	snap := (*ptcost.Version)(nil).Snapshot(1_000_000)
	if snap.Price != nil {
		t.Fatalf("nil version snapshot Price = %+v, want nil", snap.Price)
	}
	if !snap.UsesPersonalQuota() {
		t.Error("UsesPersonalQuota() = false without price, want true (multiplier 1)")
	}
	if got := snap.ReservePT(100, 64, 4096); got != 0 {
		t.Errorf("ReservePT(no price) = %d, want 0", got)
	}
	if got := snap.ActualPT(10, 5, 0); got != 0 {
		t.Errorf("ActualPT(no price) = %d, want 0", got)
	}
	if list, pt := snap.Ledger(10, 5, 0); list != 0 || pt != 0 {
		t.Errorf("Ledger(no price) = %d/%d, want 0/0", list, pt)
	}
}

// PriceVersionAt returns a miss (nil error) for an unknown model.
func TestPriceVersionAt_UnknownModel(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	if _, ok, err := ptcost.PriceVersionAt(context.Background(), db, "mdl_unknown", time.Now()); err != nil || ok {
		t.Fatalf("PriceVersionAt(unknown) = ok %v err %v, want miss", ok, err)
	}
}

func ptr[T any](v T) *T { return &v }

// T-MT-09: UsageEvent stores no money column — cost is computed from the
// price version and token counts at query/ledger time.
func TestSchema_UsageEventsStoresNoMoney(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	var cols int
	if err := db.QueryRow(`SELECT count(*) FROM information_schema.columns
		WHERE table_name = 'usage_events' AND (column_name ILIKE '%cost%' OR column_name ILIKE '%price%' OR column_name ILIKE '%amount%')`).Scan(&cols); err != nil {
		t.Fatal(err)
	}
	if cols != 0 {
		t.Fatalf("usage_events has %d money-like columns, want 0", cols)
	}
}

// PriceVersionsAt is the batch form of PriceVersionAt: one query resolves the
// covering version per model; models without a covering version are absent.
func TestPriceVersionsAt_MatchesSingleLookup(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	ctx := context.Background()
	for _, m := range []struct{ id, name string }{{"mdl_a", "a"}, {"mdl_b", "b"}, {"mdl_c", "c"}} {
		if _, err := db.Exec(`INSERT INTO models (id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens, status)
			VALUES ($1, $2, 'openai', 'openai/' || $2, '{text}', 128000, 4096, 'active')`, m.id, m.name); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO model_prices (id, model_id, input_price, output_price, effective_from, effective_to) VALUES
		('mpx_a_old', 'mdl_a', 100, 200, '2026-01-01T00:00:00Z', '2026-06-01T00:00:00Z'),
		('mpx_a_new', 'mdl_a', 300, 400, '2026-06-01T00:00:00Z', NULL),
		('mpx_b', 'mdl_b', 500, 600, '2026-01-01T00:00:00Z', NULL)`); err != nil {
		t.Fatal(err)
	}
	got, err := ptcost.PriceVersionsAt(ctx, db, []string{"mdl_a", "mdl_b", "mdl_c"}, ts("2026-07-01T00:00:00Z"))
	if err != nil {
		t.Fatalf("PriceVersionsAt: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("versions = %v, want 2 entries", got)
	}
	if got["mdl_a"].ID != "mpx_a_new" || got["mdl_a"].InputPrice != 300 {
		t.Errorf("mdl_a version = %+v, want mpx_a_new 300", got["mdl_a"])
	}
	if got["mdl_b"].ID != "mpx_b" || got["mdl_b"].InputPrice != 500 {
		t.Errorf("mdl_b version = %+v, want mpx_b 500", got["mdl_b"])
	}
	if _, ok := got["mdl_c"]; ok {
		t.Error("mdl_c has no price version but was returned")
	}
	// Empty input is an empty map, not an error.
	empty, err := ptcost.PriceVersionsAt(ctx, db, nil, time.Now())
	if err != nil || len(empty) != 0 {
		t.Fatalf("PriceVersionsAt(empty) = %v %v", empty, err)
	}
}
