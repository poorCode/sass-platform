package server_test

import (
	"net/http"
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/testutil/fakerouter"
)

// T-PQ-04: calls made with a Personal API Key carry the owning user id on
// both the CallRecord and the UsageEvent (non-streaming and streaming); calls
// made with a Project API Key leave the user id empty.
func TestHTTP_PersonalKeyAttributionOnMeteringEvents(t *testing.T) {
	routerURL, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioNonStreamOK})
	e := startFullServer(t, withRouter(routerURL))
	pk := seedPersonalKey(t, e, "")

	// Personal key, non-streaming.
	resp := e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(pk.key))
	if body := readBody(t, resp); resp.StatusCode != http.StatusOK {
		t.Fatalf("personal chat = %d %s", resp.StatusCode, body)
	}
	ev := waitEvent(t, e, resp.Header.Get("x-request-id"))
	if ev.CallRecord.UserID != pk.userID || ev.UsageEvent == nil || ev.UsageEvent.UserID != pk.userID {
		t.Fatalf("personal event attribution: call_record.user_id=%q usage_event.user_id=%v, want %s",
			ev.CallRecord.UserID, ev.UsageEvent, pk.userID)
	}

	// Personal key, streaming.
	sresp := e.do(http.MethodPost, "/v1/chat/completions", streamChatBody("gpt-x", nil), authHeader(pk.key))
	if body := readBody(t, sresp); sresp.StatusCode != http.StatusOK {
		t.Fatalf("personal stream = %d %s", sresp.StatusCode, body)
	}
	sev := waitEvent(t, e, sresp.Header.Get("x-request-id"))
	if sev.CallRecord.UserID != pk.userID || sev.UsageEvent == nil || sev.UsageEvent.UserID != pk.userID {
		t.Fatalf("personal stream attribution: call_record.user_id=%q usage_event.user_id=%v, want %s",
			sev.CallRecord.UserID, sev.UsageEvent, pk.userID)
	}

	// Project key: user id stays empty on both records.
	presp := e.do(http.MethodPost, "/v1/chat/completions", chatBody("gpt-x"), authHeader(e.key))
	if body := readBody(t, presp); presp.StatusCode != http.StatusOK {
		t.Fatalf("project chat = %d %s", presp.StatusCode, body)
	}
	pev := waitEvent(t, e, presp.Header.Get("x-request-id"))
	if pev.CallRecord.UserID != "" || (pev.UsageEvent != nil && pev.UsageEvent.UserID != "") {
		t.Fatalf("project key event carries user id: %+v %+v", pev.CallRecord, pev.UsageEvent)
	}
}

// T-PQ-04: a preflight rejection on a personal key (model not found) still
// records the owning user on the unmetered CallRecord and produces no
// UsageEvent.
func TestHTTP_PersonalKeyPreflightRejectionKeepsUserOnCallRecord(t *testing.T) {
	e := startFullServer(t, withRouter(startFakeRouterURL(t)))
	pk := seedPersonalKey(t, e, "")
	resp := e.do(http.MethodPost, "/v1/chat/completions", chatBody("no-such-model"), authHeader(pk.key))
	if body := readBody(t, resp); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d %s", resp.StatusCode, body)
	}
	ev := waitEvent(t, e, resp.Header.Get("x-request-id"))
	if ev.UsageEvent != nil || ev.CallRecord.Metered {
		t.Fatalf("preflight rejection produced a usage event: %+v", ev)
	}
	if ev.CallRecord.UserID != pk.userID {
		t.Fatalf("call_record.user_id = %q, want %s", ev.CallRecord.UserID, pk.userID)
	}
}

func startFakeRouterURL(t *testing.T) string {
	t.Helper()
	u, _ := startFakeRouter(t, fakerouter.Options{Scenario: fakerouter.ScenarioNonStreamOK})
	return u
}
