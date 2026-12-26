package server_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// T-CAT-01 / T-GW-08: GET /v1/models lists active + deprecated models (not
// disabled/retired) in desc order by default, with first_id/last_id/has_more
// and cursor pagination via limit/order/after.
func TestHTTP_ModelsListAndPagination(t *testing.T) {
	e := startFullServer(t)

	// Unauthenticated → 401 missing_api_key with x-request-id.
	resp := e.do(http.MethodGet, "/v1/models", nil, nil)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusUnauthorized || decodeErr(t, body).Error.Code != "missing_api_key" {
		t.Fatalf("unauth status = %d %s", resp.StatusCode, body)
	}

	resp = e.do(http.MethodGet, "/v1/models", nil, authHeader(e.key))
	body = readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d %s", resp.StatusCode, body)
	}
	var list struct {
		Object string `json:"object"`
		Data   []struct {
			ID      string `json:"id"`
			Object  string `json:"object"`
			Created int64  `json:"created"`
			OwnedBy string `json:"owned_by"`
		} `json:"data"`
		FirstID *string `json:"first_id"`
		LastID  *string `json:"last_id"`
		HasMore bool    `json:"has_more"`
	}
	decodeJSON(t, body, &list)
	if list.Object != "list" || len(list.Data) != 2 || list.HasMore {
		t.Fatalf("list = %+v", list)
	}
	// desc default: gpt-x before embed-x.
	if list.Data[0].ID != "gpt-x" || list.Data[1].ID != "embed-x" {
		t.Fatalf("order = %v, %v", list.Data[0].ID, list.Data[1].ID)
	}
	if list.Data[0].Object != "model" || list.Data[0].OwnedBy != "openai" || list.Data[0].Created != 1730000000 {
		t.Fatalf("model object = %+v", list.Data[0])
	}
	if list.FirstID == nil || *list.FirstID != "gpt-x" || list.LastID == nil || *list.LastID != "embed-x" {
		t.Fatalf("first_id/last_id = %v/%v", list.FirstID, list.LastID)
	}

	// limit=1 first page has_more true; after=gpt-x returns embed-x.
	resp = e.do(http.MethodGet, "/v1/models?limit=1", nil, authHeader(e.key))
	body = readBody(t, resp)
	decodeJSON(t, body, &list)
	if resp.StatusCode != http.StatusOK || len(list.Data) != 1 || list.Data[0].ID != "gpt-x" || !list.HasMore {
		t.Fatalf("limit=1 status = %d body = %s", resp.StatusCode, body)
	}
	resp = e.do(http.MethodGet, "/v1/models?limit=1&after=gpt-x", nil, authHeader(e.key))
	body = readBody(t, resp)
	decodeJSON(t, body, &list)
	if resp.StatusCode != http.StatusOK || len(list.Data) != 1 || list.Data[0].ID != "embed-x" || list.HasMore {
		t.Fatalf("after=gpt-x status = %d body = %s", resp.StatusCode, body)
	}

	// asc order.
	resp = e.do(http.MethodGet, "/v1/models?order=asc", nil, authHeader(e.key))
	body = readBody(t, resp)
	decodeJSON(t, body, &list)
	if resp.StatusCode != http.StatusOK || len(list.Data) != 2 || list.Data[0].ID != "embed-x" {
		t.Fatalf("asc status = %d body = %s", resp.StatusCode, body)
	}

	// Validation errors: limit out of range / non-integer, bad order.
	for _, q := range []string{"limit=0", "limit=-1", "limit=10001", "limit=abc", "order=up"} {
		resp = e.do(http.MethodGet, "/v1/models?"+q, nil, authHeader(e.key))
		body = readBody(t, resp)
		ev := decodeErr(t, body).Error
		if resp.StatusCode != http.StatusBadRequest || ev.Code != "invalid_request" || ev.Param == nil {
			t.Fatalf("query %q: status = %d body = %s", q, resp.StatusCode, body)
		}
		if q == "limit=0" || q == "order=up" {
			wantParam := "limit"
			if q == "order=up" {
				wantParam = "order"
			}
			if *ev.Param != wantParam {
				t.Fatalf("query %q: param = %q, want %q", q, *ev.Param, wantParam)
			}
			// v1-contract §6: 4xx (except 408/409/429) carry x-should-retry: false.
			if got := resp.Header.Get("x-should-retry"); got != "false" {
				t.Fatalf("query %q: x-should-retry = %q, want false", q, got)
			}
		}
		if ev.RequestID == nil || *ev.RequestID != resp.Header.Get("x-request-id") {
			t.Fatalf("query %q: request_id mismatch: %s vs header %q", q, body, resp.Header.Get("x-request-id"))
		}
	}
}

// T-CAT-01: GET /v1/models/:id returns a callable model; disabled, retired
// and unknown ids are 404 model_not_found.
func TestHTTP_ModelByID(t *testing.T) {
	e := startFullServer(t)
	cases := []struct {
		id     string
		status int
		code   string
	}{
		{"gpt-x", 200, ""},
		{"embed-x", 200, ""},
		{"off-x", 404, "model_not_found"},
		{"old-x", 404, "model_not_found"},
		{"nope", 404, "model_not_found"},
	}
	for _, tc := range cases {
		resp := e.do(http.MethodGet, "/v1/models/"+tc.id, nil, authHeader(e.key))
		body := readBody(t, resp)
		if resp.StatusCode != tc.status {
			t.Fatalf("GET /v1/models/%s status = %d %s", tc.id, resp.StatusCode, body)
		}
		if tc.code != "" {
			if code := decodeErr(t, body).Error.Code; code != tc.code {
				t.Fatalf("GET /v1/models/%s code = %q, want %q", tc.id, code, tc.code)
			}
			continue
		}
		var m struct {
			ID      string `json:"id"`
			Object  string `json:"object"`
			OwnedBy string `json:"owned_by"`
			Created int64  `json:"created"`
		}
		decodeJSON(t, body, &m)
		if m.ID != tc.id || m.Object != "model" || m.OwnedBy == "" || m.Created == 0 {
			t.Fatalf("model = %+v", m)
		}
	}
}

// T-GW-01: an invalid X-Client-Request-Id is rejected with 400 invalid_request
// before authentication runs (no Authorization header present).
func TestHTTP_ClientRequestIDValidatedBeforeAuth(t *testing.T) {
	e := startFullServer(t)
	resp := e.do(http.MethodGet, "/v1/models", nil, map[string]string{
		"X-Client-Request-Id": strings.Repeat("x", 513),
	})
	body := readBody(t, resp)
	ev := decodeErr(t, body).Error
	if resp.StatusCode != http.StatusBadRequest || ev.Code != "invalid_request" || ev.Param == nil || *ev.Param != "X-Client-Request-Id" {
		t.Fatalf("status = %d body = %s", resp.StatusCode, body)
	}
	if resp.Header.Get("x-request-id") == "" {
		t.Fatal("x-request-id missing")
	}
	if resp.Header.Get("X-Client-Request-Id") != "" {
		t.Fatal("invalid X-Client-Request-Id must not be echoed")
	}

	// A valid one is echoed on success.
	resp = e.do(http.MethodGet, "/v1/models", nil, map[string]string{
		"Authorization":       "Bearer " + e.key,
		"X-Client-Request-Id": "cli-abc-123",
	})
	_ = readBody(t, resp)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("X-Client-Request-Id") != "cli-abc-123" {
		t.Fatalf("status = %d echoed = %q", resp.StatusCode, resp.Header.Get("X-Client-Request-Id"))
	}
}

// Contract golden (testdata/golden/v1/models_list.json): the live /v1/models
// response for the seeded catalog matches the fixture structurally (same
// object, entry field mapping and ordering, first_id/last_id/has_more).
func TestHTTP_ModelsListMatchesGoldenShape(t *testing.T) {
	e := startFullServer(t)
	resp := e.do(http.MethodGet, "/v1/models", nil, authHeader(e.key))
	defer resp.Body.Close()
	var live map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&live); err != nil {
		t.Fatal(err)
	}
	golden, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "golden", "v1", "models_list.json"))
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]any
	if err := json.Unmarshal(golden, &want); err != nil {
		t.Fatal(err)
	}
	if live["object"] != want["object"] || live["first_id"] != want["first_id"] ||
		live["last_id"] != want["last_id"] || live["has_more"] != want["has_more"] {
		t.Fatalf("live = %v, golden = %v", live, want)
	}
	liveData, _ := live["data"].([]any)
	wantData, _ := want["data"].([]any)
	if len(liveData) != len(wantData) {
		t.Fatalf("data len = %d, want %d", len(liveData), len(wantData))
	}
	for i := range wantData {
		wm := wantData[i].(map[string]any)
		lm := liveData[i].(map[string]any)
		for _, k := range []string{"id", "object", "created", "owned_by"} {
			if lm[k] != wm[k] {
				t.Errorf("data[%d].%s = %v, want golden %v", i, k, lm[k], wm[k])
			}
		}
	}
}

// Contract golden (testdata/golden/v1/error_envelope_400.json): the error
// envelope carries exactly the golden key set with a non-empty request_id.
func TestHTTP_ErrorEnvelopeMatchesGoldenShape(t *testing.T) {
	e := startFullServer(t)
	resp := e.do(http.MethodPost, "/v1/chat/completions", `{"model":`, authHeader(e.key))
	body := readBody(t, resp)
	var live map[string]any
	decodeJSON(t, body, &live)
	golden, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "golden", "v1", "error_envelope_400.json"))
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]any
	if err := json.Unmarshal(golden, &want); err != nil {
		t.Fatal(err)
	}
	liveErr, _ := live["error"].(map[string]any)
	wantErr, _ := want["error"].(map[string]any)
	if len(liveErr) != len(wantErr) {
		t.Fatalf("error keys = %v, want golden keys %v", liveErr, wantErr)
	}
	for k := range wantErr {
		if _, ok := liveErr[k]; !ok {
			t.Errorf("missing error key %q", k)
		}
	}
	if rid, _ := liveErr["request_id"].(string); rid == "" {
		t.Error("request_id empty")
	}
}
