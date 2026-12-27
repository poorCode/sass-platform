package server_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/gateway/internal/config"
	"github.com/poorCode/sass-platform/backend/internal/metering"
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
