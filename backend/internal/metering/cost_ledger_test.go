package metering_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/metering"
	"github.com/poorCode/sass-platform/backend/internal/partition"
)

var allMeteringTables = []string{"usage_events", "call_records", "usage_aggregates", "usage_costs"}

func ensureMeteringTables(t *testing.T, db *sql.DB, at time.Time) {
	t.Helper()
	for _, tb := range allMeteringTables {
		if _, err := partition.EnsureMonth(context.Background(), db, tb, at); err != nil {
			t.Fatalf("EnsureMonth(%s): %v", tb, err)
		}
	}
}

func seedLedgerModel(t *testing.T, db *sql.DB, id, name string, multiplierMicro int64) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO models (id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens, status, pt_multiplier_micro)
		VALUES ($1, $2, 'openai', 'openai/' || $2, '{text}', 128000, 4096, 'active', $3)
		ON CONFLICT (id) DO UPDATE SET pt_multiplier_micro = EXCLUDED.pt_multiplier_micro`, id, name, multiplierMicro); err != nil {
		t.Fatalf("seed model %s: %v", id, err)
	}
}

func seedLedgerPrice(t *testing.T, db *sql.DB, id, modelID string, input, output int64, cacheRead *int64, from time.Time, to *time.Time) {
	t.Helper()
	var cache any
	if cacheRead != nil {
		cache = *cacheRead
	}
	if _, err := db.Exec(`INSERT INTO model_prices (id, model_id, input_price, output_price, cache_read_price, effective_from, effective_to)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`, id, modelID, input, output, cache, from, to); err != nil {
		t.Fatalf("seed price %s: %v", id, err)
	}
}

func timePtr(v time.Time) *time.Time { return &v }

func int64Ptr(v int64) *int64 { return &v }

// ledgerEvent builds a metered event for a model/user with explicit token
// breakdown (testEvent's fixed 5-output split is not enough for cost math).
func ledgerEvent(at time.Time, reqID, modelID, userID string, in, out, cache int64) metering.Event {
	ev := testEvent(at, reqID, in+out)
	ev.CallRecord.UserID = userID
	ev.UsageEvent.UserID = userID
	ev.UsageEvent.ModelID = modelID
	ev.UsageEvent.ModelName = "model-" + modelID
	ev.UsageEvent.InputTokens = in
	ev.UsageEvent.OutputTokens = out
	ev.UsageEvent.CacheReadTokens = cache
	ev.UsageEvent.TotalTokens = in + out
	return ev
}

type ledgerRow struct {
	requestID      string
	eventTime      time.Time
	orgID          string
	projectID      string
	apiKeyID       string
	userID         sql.NullString
	modelID        string
	modelName      string
	listCostMicro  int64
	multiplier     int64
	ptMicro        int64
	priceVersionID sql.NullString
}

func readLedgerRow(t *testing.T, db *sql.DB, requestID string) ledgerRow {
	t.Helper()
	var r ledgerRow
	if err := db.QueryRow(`SELECT request_id, event_time, org_id, project_id, api_key_id, user_id, model_id, model_name,
		list_cost_micro, multiplier_micro, pt_micro, price_version_id
		FROM usage_costs WHERE request_id = $1`, requestID).
		Scan(&r.requestID, &r.eventTime, &r.orgID, &r.projectID, &r.apiKeyID, &r.userID, &r.modelID, &r.modelName,
			&r.listCostMicro, &r.multiplier, &r.ptMicro, &r.priceVersionID); err != nil {
		t.Fatalf("read usage_costs for %s: %v", requestID, err)
	}
	return r
}

// T-PQ-04: the pt ledger row is written in the same transaction as the usage
// event, snapshotting the price version matched by event time, the model's pt
// multiplier and the resulting list cost / pt in integer micro-units. The
// owning user is recorded on usage_events, call_records, usage_costs and the
// incremental aggregates (user_id dimension).
func TestPGWriter_WritesUsageCostLedgerWithSnapshot(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	ensureMeteringTables(t, db, at)
	seedLedgerModel(t, db, "mdl_paid", "gpt-paid", 1_500_000)
	seedLedgerPrice(t, db, "mpr_old", "mdl_paid", 1_000_000, 2_000_000, int64Ptr(500_000),
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), timePtr(time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)))
	seedLedgerPrice(t, db, "mpr_new", "mdl_paid", 2_000_000, 4_000_000, int64Ptr(1_000_000),
		time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC), nil)

	// Event after the price change: input 1M @ $2 = 2.0, output 0.5M @ $4 =
	// 2.0, cache 1M @ $1 = 1.0 => list 5.0 USD = 5,000,000 micro.
	// Multiplier 1.5 => pt 7,500,000 micro.
	ev := ledgerEvent(at, "req_ledger_1", "mdl_paid", "usr_a", 1_000_000, 500_000, 1_000_000)
	w := metering.NewPGWriter()
	res, err := w.Write(context.Background(), db, ev)
	if err != nil {
		t.Fatalf("Write: %v", err)
	}
	if !res.UsageEventInserted {
		t.Fatalf("result = %+v", res)
	}
	row := readLedgerRow(t, db, "req_ledger_1")
	if row.orgID != "org_test" || row.projectID != "prj_test" || row.apiKeyID != "key_test" ||
		row.modelID != "mdl_paid" || row.modelName != "model-mdl_paid" {
		t.Fatalf("ledger identity = %+v", row)
	}
	if !row.userID.Valid || row.userID.String != "usr_a" {
		t.Fatalf("ledger user_id = %+v, want usr_a", row.userID)
	}
	if !row.eventTime.Equal(at) {
		t.Fatalf("ledger event_time = %s, want %s", row.eventTime, at)
	}
	if row.listCostMicro != 5_000_000 || row.multiplier != 1_500_000 || row.ptMicro != 7_500_000 {
		t.Fatalf("ledger costs = list %d multiplier %d pt %d, want 5000000/1500000/7500000",
			row.listCostMicro, row.multiplier, row.ptMicro)
	}
	if !row.priceVersionID.Valid || row.priceVersionID.String != "mpr_new" {
		t.Fatalf("ledger price_version_id = %+v, want mpr_new", row.priceVersionID)
	}

	// usage_events and call_records carry the owning user.
	var ueUser, crUser sql.NullString
	if err := db.QueryRow(`SELECT user_id FROM usage_events WHERE request_id = 'req_ledger_1'`).Scan(&ueUser); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT user_id FROM call_records WHERE request_id = 'req_ledger_1'`).Scan(&crUser); err != nil {
		t.Fatal(err)
	}
	if !ueUser.Valid || ueUser.String != "usr_a" || !crUser.Valid || crUser.String != "usr_a" {
		t.Fatalf("usage_events.user_id = %+v call_records.user_id = %+v, want usr_a", ueUser, crUser)
	}
	// Incremental aggregates carry the user dimension on both hour and day.
	for _, gran := range []string{"hour", "day"} {
		var n int
		if err := db.QueryRow(`SELECT count(*) FROM usage_aggregates WHERE granularity = $1 AND user_id = 'usr_a' AND project_id = 'prj_test'`, gran).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Errorf("%s aggregate rows for user usr_a = %d, want 1", gran, n)
		}
	}
	// No project-key (user_id = '') aggregate row exists for this personal-only event.
	assertCount(t, db, `SELECT count(*) FROM usage_aggregates WHERE user_id = ''`, 0)

	// Event before the price change in a different month, with another user:
	// input 1M @ $1 = 1.0, output 1M @ $2 = 2.0, cache 1M @ $0.5 = 0.5 => list
	// 3.5 USD = 3,500,000; multiplier 1.5 => pt 5,250,000.
	earlier := time.Date(2026, 5, 15, 10, 0, 0, 0, time.UTC)
	ensureMeteringTables(t, db, earlier)
	evOld := ledgerEvent(earlier, "req_ledger_old", "mdl_paid", "usr_b", 1_000_000, 1_000_000, 1_000_000)
	if _, err := w.Write(context.Background(), db, evOld); err != nil {
		t.Fatalf("Write old: %v", err)
	}
	old := readLedgerRow(t, db, "req_ledger_old")
	if old.listCostMicro != 3_500_000 || old.multiplier != 1_500_000 || old.ptMicro != 5_250_000 ||
		!old.priceVersionID.Valid || old.priceVersionID.String != "mpr_old" {
		t.Fatalf("old ledger = %+v, want list 3500000 mult 1500000 pt 5250000 mpr_old", old)
	}
}

// T-PQ-04: a redelivered request_id does not write a second ledger row and a
// duplicate with a different payload keeps the first snapshot.
func TestPGWriter_LedgerIdempotentByRequestID(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	ensureMeteringTables(t, db, at)
	seedLedgerModel(t, db, "mdl_paid", "gpt-paid", 1_000_000)
	seedLedgerPrice(t, db, "mpr_1", "mdl_paid", 1_000_000, 1_000_000, nil,
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), nil)

	w := metering.NewPGWriter()
	first := ledgerEvent(at, "req_dup_ledger", "mdl_paid", "usr_a", 1_000_000, 0, 0)
	if _, err := w.Write(context.Background(), db, first); err != nil {
		t.Fatal(err)
	}
	// Exact redelivery and a changed payload (different tokens/user/model).
	if _, err := w.Write(context.Background(), db, first); err != nil {
		t.Fatal(err)
	}
	changed := ledgerEvent(at, "req_dup_ledger", "mdl_paid", "usr_b", 9_000_000, 9_000_000, 0)
	res, err := w.Write(context.Background(), db, changed)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Duplicate || !res.PayloadMismatch {
		t.Fatalf("changed duplicate result = %+v, want Duplicate+PayloadMismatch", res)
	}
	assertCount(t, db, `SELECT count(*) FROM usage_costs WHERE request_id = 'req_dup_ledger'`, 1)
	row := readLedgerRow(t, db, "req_dup_ledger")
	if row.listCostMicro != 1_000_000 || row.ptMicro != 1_000_000 || !row.userID.Valid || row.userID.String != "usr_a" {
		t.Fatalf("kept ledger row = %+v, want the first payload (usr_a, 1000000 micro)", row)
	}
}

// T-PQ-04: multiplier 0 (不扣预算模型) yields pt 0 while the list cost is
// still recorded; a multiplier change after the fact does not alter existing
// ledger rows and new events use the new multiplier; no price version yields
// pt 0, list cost 0 and a NULL price_version_id; a missing model row yields
// multiplier 0.
func TestPGWriter_LedgerMultiplierAndPriceEdgeCases(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	ensureMeteringTables(t, db, at)
	seedLedgerModel(t, db, "mdl_free", "gpt-free", 0)
	seedLedgerPrice(t, db, "mpr_free", "mdl_free", 1_000_000, 2_000_000, int64Ptr(500_000),
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), nil)
	seedLedgerModel(t, db, "mdl_unpriced", "gpt-unpriced", 1_500_000)
	seedLedgerModel(t, db, "mdl_swing", "gpt-swing", 1_000_000)
	seedLedgerPrice(t, db, "mpr_swing", "mdl_swing", 400_000, 0, nil,
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), nil)
	w := metering.NewPGWriter()

	// Multiplier 0: list cost 1M input @ $1 = 1,000,000; pt 0.
	if _, err := w.Write(context.Background(), db, ledgerEvent(at, "req_free", "mdl_free", "usr_a", 1_000_000, 0, 0)); err != nil {
		t.Fatal(err)
	}
	free := readLedgerRow(t, db, "req_free")
	if free.listCostMicro != 1_000_000 || free.multiplier != 0 || free.ptMicro != 0 {
		t.Fatalf("non-budget ledger = %+v, want list 1000000 mult 0 pt 0", free)
	}

	// No price version covering the event time: pt 0, list 0, NULL version,
	// but the model's current multiplier is still snapshotted.
	if _, err := w.Write(context.Background(), db, ledgerEvent(at, "req_unpriced", "mdl_unpriced", "usr_a", 1_000_000, 0, 0)); err != nil {
		t.Fatal(err)
	}
	unpriced := readLedgerRow(t, db, "req_unpriced")
	if unpriced.listCostMicro != 0 || unpriced.ptMicro != 0 || unpriced.multiplier != 1_500_000 || unpriced.priceVersionID.Valid {
		t.Fatalf("unpriced ledger = %+v, want list 0 pt 0 mult 1500000 null price_version_id", unpriced)
	}

	// Missing model row: multiplier 0, no price version, zero costs.
	if _, err := w.Write(context.Background(), db, ledgerEvent(at, "req_nomodel", "mdl_missing", "usr_a", 1_000_000, 0, 0)); err != nil {
		t.Fatal(err)
	}
	noModel := readLedgerRow(t, db, "req_nomodel")
	if noModel.listCostMicro != 0 || noModel.ptMicro != 0 || noModel.multiplier != 0 || noModel.priceVersionID.Valid {
		t.Fatalf("missing-model ledger = %+v, want zeros and NULL price_version_id", noModel)
	}

	// Multiplier change after the fact: existing row unchanged, new event uses
	// the new multiplier.
	// 1M input @ $0.40 = 400,000 micro; multiplier 1.0 -> 400,000 pt.
	if _, err := w.Write(context.Background(), db, ledgerEvent(at, "req_swing_1", "mdl_swing", "usr_a", 1_000_000, 0, 0)); err != nil {
		t.Fatal(err)
	}
	before := readLedgerRow(t, db, "req_swing_1")
	if before.listCostMicro != 400_000 || before.multiplier != 1_000_000 || before.ptMicro != 400_000 {
		t.Fatalf("swing before = %+v", before)
	}
	if _, err := db.Exec(`UPDATE models SET pt_multiplier_micro = 500000 WHERE id = 'mdl_swing'`); err != nil {
		t.Fatal(err)
	}
	after := readLedgerRow(t, db, "req_swing_1")
	if after.multiplier != 1_000_000 || after.ptMicro != 400_000 {
		t.Fatalf("historical ledger row changed after multiplier update: %+v", after)
	}
	// 1M input @ $0.40 = 400,000 list; multiplier 0.5 -> 200,000 pt.
	if _, err := w.Write(context.Background(), db, ledgerEvent(at, "req_swing_2", "mdl_swing", "usr_a", 1_000_000, 0, 0)); err != nil {
		t.Fatal(err)
	}
	next := readLedgerRow(t, db, "req_swing_2")
	if next.listCostMicro != 400_000 || next.multiplier != 500_000 || next.ptMicro != 200_000 {
		t.Fatalf("swing after = %+v, want list 400000 mult 500000 pt 200000", next)
	}
}

// T-PQ-04: project key calls record NULL user_id on usage_events / call_records
// / usage_costs and ” in usage_aggregates; an unmetered call record still
// records its user but writes no ledger row and no aggregates.
func TestPGWriter_UserAttributionNullableAndProjectKeys(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	ensureMeteringTables(t, db, at)
	seedLedgerModel(t, db, "mdl_paid", "gpt-paid", 1_000_000)
	seedLedgerPrice(t, db, "mpr_1", "mdl_paid", 1_000_000, 0, nil,
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), nil)
	w := metering.NewPGWriter()

	// Project key event (no user id).
	if _, err := w.Write(context.Background(), db, ledgerEvent(at, "req_project", "mdl_paid", "", 1_000_000, 0, 0)); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`SELECT user_id FROM usage_events WHERE request_id = 'req_project'`,
		`SELECT user_id FROM call_records WHERE request_id = 'req_project'`,
		`SELECT user_id FROM usage_costs WHERE request_id = 'req_project'`,
	} {
		var user sql.NullString
		if err := db.QueryRow(q).Scan(&user); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		if user.Valid {
			t.Errorf("%s = %q, want NULL", q, user.String)
		}
	}
	assertCount(t, db, `SELECT count(*) FROM usage_aggregates WHERE user_id = '' AND project_id = 'prj_test'`, 2) // hour + day
	assertCount(t, db, `SELECT count(*) FROM usage_aggregates WHERE user_id <> ''`, 0)
	// Ledger cost math is independent of attribution.
	row := readLedgerRow(t, db, "req_project")
	if row.listCostMicro != 1_000_000 || row.ptMicro != 1_000_000 {
		t.Fatalf("project ledger = %+v", row)
	}

	// Unmetered call record with a user: call_records.user_id is stored, no
	// usage_events / usage_costs row is written.
	note := metering.NotePreflightRejected
	unmetered := metering.Event{CallRecord: metering.CallRecord{
		RequestID: "req_unmetered_personal", OrgID: "org_test", ProjectID: "prj_test", APIKeyID: "key_personal",
		UserID: "usr_a", Endpoint: "/v1/chat/completions", HTTPStatus: 429, UsageNote: &note, Metered: false, RecordedAt: at,
	}}
	res, err := w.Write(context.Background(), db, unmetered)
	if err != nil {
		t.Fatal(err)
	}
	if !res.CallRecordInserted || res.UsageEventInserted {
		t.Fatalf("unmetered result = %+v", res)
	}
	var crUser sql.NullString
	if err := db.QueryRow(`SELECT user_id FROM call_records WHERE request_id = 'req_unmetered_personal'`).Scan(&crUser); err != nil || !crUser.Valid || crUser.String != "usr_a" {
		t.Fatalf("unmetered call_records.user_id = %+v (%v), want usr_a", crUser, err)
	}
	assertCount(t, db, `SELECT count(*) FROM usage_costs WHERE request_id = 'req_unmetered_personal'`, 0)
	assertCount(t, db, `SELECT count(*) FROM usage_events WHERE request_id = 'req_unmetered_personal'`, 0)
}

// T-PQ-04: the ledger row is written in the same transaction as usage_events:
// when the usage_costs insert fails (missing partition), the whole event is
// rolled back (no usage_events, call_records, aggregates or dedup keys).
func TestPGWriter_LedgerSameTransactionRollsBackEvent(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	at := time.Date(2027, 3, 10, 10, 0, 0, 0, time.UTC)
	// Only the three legacy tables get a partition; usage_costs does not.
	for _, tb := range []string{"usage_events", "call_records", "usage_aggregates"} {
		if _, err := partition.EnsureMonth(context.Background(), db, tb, at); err != nil {
			t.Fatal(err)
		}
	}
	seedLedgerModel(t, db, "mdl_paid", "gpt-paid", 1_000_000)
	seedLedgerPrice(t, db, "mpr_1", "mdl_paid", 1_000_000, 0, nil,
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), nil)

	res, err := metering.NewPGWriter().Write(context.Background(), db, ledgerEvent(at, "req_tx_rollback", "mdl_paid", "usr_a", 1_000_000, 0, 0))
	if err == nil {
		t.Fatalf("Write with missing usage_costs partition succeeded: %+v", res)
	}
	assertCount(t, db, `SELECT count(*) FROM usage_events`, 0)
	assertCount(t, db, `SELECT count(*) FROM call_records`, 0)
	assertCount(t, db, `SELECT count(*) FROM usage_aggregates`, 0)
	assertCount(t, db, `SELECT count(*) FROM usage_event_keys WHERE request_id = 'req_tx_rollback'`, 0)
	assertCount(t, db, `SELECT count(*) FROM call_record_keys WHERE request_id = 'req_tx_rollback'`, 0)
}

// T-PQ-04 (M2): usage_costs.multiplier_micro comes from the request-start
// snapshot carried on the metering event (PTMultiplierMicro), not from the
// model's multiplier at consumer write time. A delayed/replayed event whose
// model multiplier changed in between keeps the old multiplier and pt; events
// produced without the field (older gateways, synthetic tests) fall back to
// the current models.pt_multiplier_micro.
func TestPGWriter_LedgerUsesEventMultiplierSnapshot(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	ensureMeteringTables(t, db, at)
	seedLedgerModel(t, db, "mdl_snap", "gpt-snap", 2_000_000)
	seedLedgerPrice(t, db, "mpr_snap", "mdl_snap", 1_000_000, 0, nil,
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), nil)
	w := metering.NewPGWriter()

	// Event captured while the model multiplier was 0.5 (500000), persisted
	// after ops changed the model to 2.0 (2000000).
	ev := ledgerEvent(at, "req_snap_old_mult", "mdl_snap", "usr_a", 1_000_000, 0, 0)
	ev.UsageEvent.PTMultiplierMicro = int64Ptr(500_000)
	if _, err := w.Write(context.Background(), db, ev); err != nil {
		t.Fatal(err)
	}
	got := readLedgerRow(t, db, "req_snap_old_mult")
	if got.multiplier != 500_000 || got.ptMicro != 500_000 || got.listCostMicro != 1_000_000 {
		t.Fatalf("snapshot ledger = %+v, want list 1000000 mult 500000 pt 500000", got)
	}

	// Explicit 0 snapshot (不扣预算模型 at request start) stays 0 even after the
	// model becomes budgeted.
	evZero := ledgerEvent(at, "req_snap_zero_mult", "mdl_snap", "usr_a", 1_000_000, 0, 0)
	evZero.UsageEvent.PTMultiplierMicro = int64Ptr(0)
	if _, err := w.Write(context.Background(), db, evZero); err != nil {
		t.Fatal(err)
	}
	if gotZero := readLedgerRow(t, db, "req_snap_zero_mult"); gotZero.multiplier != 0 || gotZero.ptMicro != 0 {
		t.Fatalf("zero-snapshot ledger = %+v, want mult 0 pt 0", gotZero)
	}

	// Event without the field (older gateway / synthetic): fall back to the
	// current DB multiplier (2.0 -> pt 2,000,000).
	if _, err := w.Write(context.Background(), db, ledgerEvent(at, "req_snap_fallback", "mdl_snap", "usr_a", 1_000_000, 0, 0)); err != nil {
		t.Fatal(err)
	}
	fb := readLedgerRow(t, db, "req_snap_fallback")
	if fb.multiplier != 2_000_000 || fb.ptMicro != 2_000_000 || fb.listCostMicro != 1_000_000 {
		t.Fatalf("fallback ledger = %+v, want list 1000000 mult 2000000 pt 2000000", fb)
	}

	// Missing model row with an explicit snapshot: multiplier comes from the
	// event (still no price version -> list/pt 0); the fallback path keeps
	// multiplier 0 for a missing model row.
	evNoModel := ledgerEvent(at, "req_snap_nomodel", "mdl_missing_snap", "usr_a", 1_000_000, 0, 0)
	evNoModel.UsageEvent.PTMultiplierMicro = int64Ptr(750_000)
	if _, err := w.Write(context.Background(), db, evNoModel); err != nil {
		t.Fatal(err)
	}
	nm := readLedgerRow(t, db, "req_snap_nomodel")
	if nm.multiplier != 750_000 || nm.listCostMicro != 0 || nm.ptMicro != 0 || nm.priceVersionID.Valid {
		t.Fatalf("missing-model snapshot ledger = %+v, want mult 750000 list 0 pt 0 null version", nm)
	}
}

// T-PQ-04 (M2): the optional PTMultiplierMicro field survives the JSON round
// trip through the metering event encoding used by the Redis Stream, both when
// set (including explicit 0) and when absent.
func TestUsageEventMultiplierJSONRoundTrip(t *testing.T) {
	ev := metering.Event{
		CallRecord: metering.CallRecord{RequestID: "req_json_snap"},
		UsageEvent: &metering.UsageEvent{RequestID: "req_json_snap", PTMultiplierMicro: int64Ptr(0)},
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"pt_multiplier_micro":0`) {
		t.Fatalf("explicit zero multiplier omitted from JSON: %s", raw)
	}
	var decoded metering.Event
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.UsageEvent.PTMultiplierMicro == nil || *decoded.UsageEvent.PTMultiplierMicro != 0 {
		t.Fatalf("decoded multiplier = %v, want explicit 0", decoded.UsageEvent.PTMultiplierMicro)
	}
	// Absent field decodes to nil; omitempty keeps it out of the wire form.
	ev.UsageEvent.PTMultiplierMicro = nil
	raw, err = json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "pt_multiplier_micro") {
		t.Fatalf("nil multiplier should be omitted: %s", raw)
	}
	decoded = metering.Event{}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.UsageEvent.PTMultiplierMicro != nil {
		t.Fatalf("absent multiplier decoded to %d, want nil", *decoded.UsageEvent.PTMultiplierMicro)
	}
}
