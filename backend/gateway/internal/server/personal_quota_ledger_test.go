package server_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/gateway/internal/config"
	"github.com/poorCode/sass-platform/backend/internal/metering"
	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
	"github.com/poorCode/sass-platform/backend/internal/testutil/fakerouter"
)

// T-PQ-10 (ledger vs gateway actual pt consistency): the gateway's lease
// release and the usage consumer's usage_costs pt ledger compute the actual pt
// of a Personal API Key call with the same ptcalc rule and the same price and
// multiplier snapshot, so the Redis personal counter equals SUM(usage_costs.
// pt_micro) for the member after metering is persisted.
func TestHTTP_PersonalQuota_ActualPTMatchesUsageCostsLedger(t *testing.T) {
	routerURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioNonStreamOK})
	// Multiplier 1.5 so both the price and the multiplier contribute to the
	// rounding: list 10*1 + 5*2 = 20 micro -> pt 30.
	// Align the fake gateway clock with real time so the event time lands in a
	// provisioned monthly partition and in the same UTC month as the Redis
	// personal counter (Redis TIME).
	nowOpt := func(_ *config.Config, fe *fullEnv) { fe.clk.Set(time.Now().UTC()) }
	e := startFullServer(t, withRouter(routerURL), withPricing(t, "mdl_active", 1_500_000), nowOpt)
	pk := seedPersonalKey(t, e, "")
	setPersonalQuota(t, e, pk, 200_000_000)

	// Two calls: each adds 30 micro-pt to the gateway counter and the ledger.
	for i := 0; i < 2; i++ {
		resp := e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(pk.key))
		if body := readBody(t, resp); resp.StatusCode != http.StatusOK {
			t.Fatalf("call %d: status = %d body = %s", i, resp.StatusCode, body)
		}
		ev := waitEvent(t, e, resp.Header.Get("x-request-id"))
		if ev.UsageEvent == nil {
			t.Fatalf("call %d: usage event missing", i)
		}
		// Insert through the same PG writer the usage consumer uses (writes
		// usage_events + the usage_costs pt ledger row in one transaction).
		wr, err := metering.NewPGWriter().Write(context.Background(), e.db, ev)
		if err != nil {
			t.Fatalf("call %d: PGWriter.Write: %v", i, err)
		}
		if !wr.UsageEventInserted {
			t.Fatalf("call %d: usage event not inserted: %+v", i, wr)
		}
	}

	var ledgerPT, ledgerList, ledgerMult int64
	if err := e.db.QueryRow(`SELECT COALESCE(SUM(list_cost_micro), 0), MIN(multiplier_micro), COALESCE(SUM(pt_micro), 0)
		FROM usage_costs WHERE org_id = $1 AND user_id = $2`, e.orgID, pk.userID).Scan(&ledgerList, &ledgerMult, &ledgerPT); err != nil {
		t.Fatalf("read usage_costs: %v", err)
	}
	if ledgerList != 40 || ledgerMult != 1_500_000 || ledgerPT != 60 {
		t.Fatalf("usage_costs list/multiplier/pt = %d/%d/%d, want 40/1500000/60", ledgerList, ledgerMult, ledgerPT)
	}
	// The gateway's released personal counter equals the ledger pt total.
	waitPersonalCounter(t, e, pk.userID, ledgerPT)
}

// T-PQ-10 (M2): the gateway stamps each UsageEvent with the request-start
// catalog snapshot's pt multiplier. A delayed event persisted after ops
// changes the model's multiplier still records the request-start multiplier
// and pt in usage_costs (matching the pt the gateway reserved/released), while
// a later call uses the new snapshot.
func TestHTTP_PersonalQuota_UsageEventCarriesRequestStartMultiplier(t *testing.T) {
	routerURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioNonStreamOK})
	nowOpt := func(_ *config.Config, fe *fullEnv) { fe.clk.Set(time.Now().UTC()) }
	e := startFullServer(t, withRouter(routerURL), withPricing(t, "mdl_active", 1_500_000), nowOpt)
	pk := seedPersonalKey(t, e, "")
	setPersonalQuota(t, e, pk, 200_000_000)

	// Call 1 while the multiplier is 1.5: list 20 micro -> pt 30. Capture the
	// emitted event but do NOT persist it yet.
	resp1 := e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(pk.key))
	if body := readBody(t, resp1); resp1.StatusCode != http.StatusOK {
		t.Fatalf("call 1: status = %d body = %s", resp1.StatusCode, body)
	}
	ev1 := waitEvent(t, e, resp1.Header.Get("x-request-id"))
	if ev1.UsageEvent == nil || ev1.UsageEvent.PTMultiplierMicro == nil || *ev1.UsageEvent.PTMultiplierMicro != 1_500_000 {
		t.Fatalf("event 1 multiplier = %v, want request-start snapshot 1500000", ev1.UsageEvent.PTMultiplierMicro)
	}
	waitPersonalCounter(t, e, pk.userID, 30)

	// Ops changes the model multiplier to 2.0 and the catalog snapshot picks it
	// up (bump the catalog version and wait for the refresh).
	if _, err := e.db.Exec(`UPDATE models SET pt_multiplier_micro = 2000000 WHERE id = 'mdl_active'`); err != nil {
		t.Fatal(err)
	}
	if _, err := ratelimit.BumpCatalogVersion(context.Background(), e.rds); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	oldMultiplierCalls := 0
	var ev2 metering.Event
	for {
		resp := e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(pk.key))
		body := readBody(t, resp)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("refresh call: status = %d body = %s", resp.StatusCode, body)
		}
		ev2 = waitEvent(t, e, resp.Header.Get("x-request-id"))
		if ev2.UsageEvent == nil || ev2.UsageEvent.PTMultiplierMicro == nil {
			t.Fatalf("event 2 missing multiplier snapshot")
		}
		if *ev2.UsageEvent.PTMultiplierMicro == 1_500_000 {
			oldMultiplierCalls++
			if time.Now().After(deadline) {
				t.Fatal("catalog snapshot did not pick up the new multiplier")
			}
			time.Sleep(25 * time.Millisecond)
			continue
		}
		break
	}
	// Call 2 sees the new multiplier 2.0: list 20 -> pt 40.
	if *ev2.UsageEvent.PTMultiplierMicro != 2_000_000 {
		t.Fatalf("event 2 multiplier = %d, want 2000000", *ev2.UsageEvent.PTMultiplierMicro)
	}
	// Every call before the refresh added 30 pt, the last one 40 pt.
	waitPersonalCounter(t, e, pk.userID, 30+30*int64(oldMultiplierCalls)+40)
	// Persist the delayed call-1 event (emitted before the change) and the
	// new call-2 event through the PG writer the consumer uses.
	for i, ev := range []metering.Event{ev1, ev2} {
		if _, err := metering.NewPGWriter().Write(context.Background(), e.db, ev); err != nil {
			t.Fatalf("persist event %d: %v", i+1, err)
		}
	}

	// Call 1's ledger row keeps the request-start 1.5 multiplier / 30 pt even
	// though it was persisted after the DB multiplier changed to 2.0.
	var mod1, pt1 int64
	if err := e.db.QueryRow(`SELECT multiplier_micro, pt_micro FROM usage_costs WHERE request_id = $1`,
		ev1.UsageEvent.RequestID).Scan(&mod1, &pt1); err != nil {
		t.Fatalf("read event 1 ledger: %v", err)
	}
	if mod1 != 1_500_000 || pt1 != 30 {
		t.Fatalf("event 1 ledger multiplier/pt = %d/%d, want 1500000/30 (request-start snapshot)", mod1, pt1)
	}
	// The Redis personal counter equals the ledger sum (30 + 40).
	var sum int64
	if err := e.db.QueryRow(`SELECT COALESCE(SUM(pt_micro), 0) FROM usage_costs WHERE org_id = $1 AND user_id = $2`,
		e.orgID, pk.userID).Scan(&sum); err != nil {
		t.Fatal(err)
	}
	if sum != 70 {
		t.Fatalf("ledger pt sum = %d, want 70 (only the two persisted events)", sum)
	}
	// Redis counter = ledger sum of the persisted events + the unpersisted
	// refresh calls that also ran at the old multiplier.
	waitPersonalCounter(t, e, pk.userID, sum+30*int64(oldMultiplierCalls))
}
