package idempotency_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/internal/idempotency"
	"github.com/poorCode/sass-platform/backend/internal/ids"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

func sharedRDS(t *testing.T) *redis.Redis {
	t.Helper()
	return redis.MustNewRedis(redis.RedisConf{Host: dbtest.RedisAddr(), Type: "node"})
}

func testOrg() string { return "org_" + strings.ToLower(ids.Real("idem")) }

func errCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var env struct {
		Error struct {
			Code  string  `json:"code"`
			Param *string `json:"param"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode envelope %q: %v", rec.Body.String(), err)
	}
	return env.Error.Code
}

func TestRedisKey_DistinguishesOrgEndpointAndKey(t *testing.T) {
	t.Parallel()
	base := idempotency.RedisKey("org_a", "POST /console/api/projects", "k1")
	if !strings.HasPrefix(base, "idempotency:org_a:") {
		t.Errorf("RedisKey = %q, want idempotency:org_a:... prefix", base)
	}
	// The client-supplied key and endpoint are hashed, not embedded verbatim.
	if strings.Contains(base, "k1") || strings.Contains(base, "projects") {
		t.Errorf("RedisKey %q leaks raw endpoint/key", base)
	}
	for _, other := range []string{
		idempotency.RedisKey("org_b", "POST /console/api/projects", "k1"),
		idempotency.RedisKey("org_a", "POST /console/api/keys/rotate", "k1"),
		idempotency.RedisKey("org_a", "POST /console/api/projects", "k2"),
	} {
		if other == base {
			t.Errorf("RedisKey collision: %q", other)
		}
	}
}

func TestStore_RecordTTLIs24Hours(t *testing.T) {
	t.Parallel()
	rds := sharedRDS(t)
	ctx := context.Background()
	store := idempotency.NewStore(rds)
	org := testOrg()
	endpoint := "POST /console/api/projects"
	t.Cleanup(func() {
		_, _ = rds.DelCtx(context.Background(), idempotency.RedisKey(org, endpoint, "k-ttl"))
	})

	res, _, err := store.Begin(ctx, org, endpoint, "k-ttl", "hash1")
	if err != nil || res != idempotency.ResultMiss {
		t.Fatalf("Begin = %v, %v; want miss", res, err)
	}
	if err := store.Complete(ctx, org, endpoint, "k-ttl", "hash1", idempotency.Response{
		Status: http.StatusCreated, Headers: map[string]string{"Content-Type": "application/json; charset=utf-8"}, Body: []byte(`{"ok":true}`),
	}); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	ttl, err := rds.TtlCtx(ctx, idempotency.RedisKey(org, endpoint, "k-ttl"))
	if err != nil {
		t.Fatal(err)
	}
	if ttl < 86300 || ttl > 86400 {
		t.Fatalf("record TTL = %ds, want ~86400s (24h)", ttl)
	}
}

func TestStore_BeginCompleteReplayConflictAbort(t *testing.T) {
	t.Parallel()
	rds := sharedRDS(t)
	ctx := context.Background()
	store := idempotency.NewStore(rds)
	org := testOrg()
	endpoint := "POST /console/api/projects"
	t.Cleanup(func() {
		_, _ = rds.DelCtx(context.Background(), idempotency.RedisKey(org, endpoint, "k1"), idempotency.RedisKey(org, endpoint, "k2"), idempotency.RedisKey(org, endpoint, "k3"))
	})

	// First claim wins; a concurrent claim with a different body conflicts, the
	// same body observes in-progress.
	if res, _, err := store.Begin(ctx, org, endpoint, "k1", "hash-a"); err != nil || res != idempotency.ResultMiss {
		t.Fatalf("first Begin = %v, %v", res, err)
	}
	if res, _, err := store.Begin(ctx, org, endpoint, "k1", "hash-b"); err != nil || res != idempotency.ResultConflict {
		t.Fatalf("Begin other body = %v, %v; want conflict", res, err)
	}
	if res, _, err := store.Begin(ctx, org, endpoint, "k1", "hash-a"); err == nil && res == idempotency.ResultMiss {
		t.Fatal("second Begin with same body re-acquired the lock")
	}
	// Complete, then replay the stored response for the same body.
	want := idempotency.Response{Status: http.StatusCreated, Headers: map[string]string{"Content-Type": "application/json"}, Body: []byte(`{"id":"prj_1"}`)}
	if err := store.Complete(ctx, org, endpoint, "k1", "hash-a", want); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	res, got, err := store.Begin(ctx, org, endpoint, "k1", "hash-a")
	if err != nil || res != idempotency.ResultReplay {
		t.Fatalf("replay Begin = %v, %v; want replay", res, err)
	}
	if got.Status != want.Status || string(got.Body) != string(want.Body) || got.Headers["Content-Type"] != "application/json" {
		t.Fatalf("replayed = %+v, want %+v", got, want)
	}
	if res, _, err := store.Begin(ctx, org, endpoint, "k1", "hash-different"); err != nil || res != idempotency.ResultConflict {
		t.Fatalf("different body after completion = %v, %v; want conflict", res, err)
	}
	// Abort releases the claim so the next attempt re-executes.
	if res, _, err := store.Begin(ctx, org, endpoint, "k2", "h"); err != nil || res != idempotency.ResultMiss {
		t.Fatalf("Begin k2 = %v, %v", res, err)
	}
	if err := store.Abort(ctx, org, endpoint, "k2", "h"); err != nil {
		t.Fatalf("Abort: %v", err)
	}
	if res, _, err := store.Begin(ctx, org, endpoint, "k2", "h"); err != nil || res != idempotency.ResultMiss {
		t.Fatalf("Begin k2 after abort = %v, %v; want miss", res, err)
	}
	// Invalid stored JSON is treated as an error, never replayed.
	key3 := idempotency.RedisKey(org, endpoint, "k3")
	if err := rds.SetexCtx(ctx, key3, "{not-json", 60); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Begin(ctx, org, endpoint, "k3", "h"); err == nil {
		t.Fatal("malformed stored record did not return an error")
	}
}

func newHandler(calls *atomic.Int32, status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("x-request-id", "req_from_handler")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, strings.ReplaceAll(body, "$N", itoa(int(n))))
	}
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func postRequest(target, body string, headers map[string]string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	return r
}

// T-AUTH-09: missing header = no dedupe; same key + same body replays the
// original response (handler runs once); same key + different body is 409
// idempotency_conflict; an error response is not cached.
func TestWrap_ReplayConflictAndMissingHeader(t *testing.T) {
	t.Parallel()
	rds := sharedRDS(t)
	org := testOrg()
	endpoint := "POST /console/api/projects"
	orgFn := func(r *http.Request) string { return org }
	t.Cleanup(func() {
		_, _ = rds.DelCtx(context.Background(), idempotency.RedisKey(org, endpoint, "idem-1"))
	})

	var calls atomic.Int32
	h := idempotency.Wrap(rds, endpoint, orgFn, newHandler(&calls, http.StatusCreated, `{"n":$N}`))

	// No header: every call executes.
	for i := 0; i < 2; i++ {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, postRequest("/console/api/projects", `{"name":"p"}`, nil))
		if rec.Code != http.StatusCreated {
			t.Fatalf("no-header status = %d", rec.Code)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("no-header handler calls = %d, want 2", calls.Load())
	}

	// Same key + same body: replay first response, handler runs once.
	hdrs := map[string]string{idempotency.Header: "idem-1"}
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, postRequest("/console/api/projects", `{"name":"p"}`, hdrs))
	if rec1.Code != http.StatusCreated || rec1.Body.String() != `{"n":3}` {
		t.Fatalf("first = %d %q", rec1.Code, rec1.Body.String())
	}
	if ct := rec1.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("first Content-Type = %q", ct)
	}
	// The volatile x-request-id from the handler is not frozen into the replay.
	if rec1.Header().Get("x-request-id") != "req_from_handler" {
		t.Fatalf("x-request-id = %q", rec1.Header().Get("x-request-id"))
	}
	rec2 := httptest.NewRecorder()
	rec2.Header().Set("x-request-id", "req_fresh")
	h.ServeHTTP(rec2, postRequest("/console/api/projects", `{"name":"p"}`, hdrs))
	if rec2.Code != http.StatusCreated || rec2.Body.String() != `{"n":3}` {
		t.Fatalf("replay = %d %q, want 201 {\"n\":3}", rec2.Code, rec2.Body.String())
	}
	if calls.Load() != 3 {
		t.Fatalf("handler calls after replay = %d, want 3 (replay must not execute)", calls.Load())
	}
	if rec2.Header().Get("x-request-id") != "req_fresh" {
		t.Fatalf("replay overwrote x-request-id: %q", rec2.Header().Get("x-request-id"))
	}
	if rec2.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("replay Content-Type = %q, want application/json", rec2.Header().Get("Content-Type"))
	}
	// Same key + different body: 409 idempotency_conflict, handler not executed.
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, postRequest("/console/api/projects", `{"name":"other"}`, hdrs))
	if rec3.Code != http.StatusConflict || errCode(t, rec3) != "idempotency_conflict" {
		t.Fatalf("conflict = %d %s, want 409 idempotency_conflict", rec3.Code, rec3.Body.String())
	}
	if calls.Load() != 3 {
		t.Fatalf("handler calls after conflict = %d, want 3", calls.Load())
	}
}

func TestWrap_ErrorsAreNotCachedAndHeaderValidated(t *testing.T) {
	t.Parallel()
	rds := sharedRDS(t)
	org := testOrg()
	endpoint := "POST /console/api/projects"
	orgFn := func(r *http.Request) string { return org }
	t.Cleanup(func() {
		_, _ = rds.DelCtx(context.Background(), idempotency.RedisKey(org, endpoint, "idem-err"), idempotency.RedisKey(org, endpoint, strings.Repeat("x", 128)))
	})

	var calls atomic.Int32
	h := idempotency.Wrap(rds, endpoint, orgFn, newHandler(&calls, http.StatusConflict, `{"error":{"code":"conflict"}}`))
	hdrs := map[string]string{idempotency.Header: "idem-err"}
	for i := 0; i < 2; i++ {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, postRequest("/console/api/projects", `{"name":"p"}`, hdrs))
		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409", rec.Code)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("handler calls = %d, want 2 (errors are not cached)", calls.Load())
	}

	// Header longer than 128 chars -> 400 validation_failed param Idempotency-Key.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, postRequest("/console/api/projects", `{"name":"p"}`, map[string]string{idempotency.Header: strings.Repeat("x", 129)}))
	if rec.Code != http.StatusBadRequest || errCode(t, rec) != "validation_failed" {
		t.Fatalf("long header = %d %s, want 400 validation_failed", rec.Code, rec.Body.String())
	}
	var env struct {
		Error struct{ Param *string } `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || env.Error.Param == nil || *env.Error.Param != idempotency.Header {
		t.Fatalf("param = %v, want %q", env.Error.Param, idempotency.Header)
	}
	if calls.Load() != 2 {
		t.Fatalf("handler calls after invalid header = %d, want 2", calls.Load())
	}

	// Exactly 128 chars is accepted.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, postRequest("/console/api/projects", `{"name":"p"}`, map[string]string{idempotency.Header: strings.Repeat("x", 128)}))
	if rec.Code != http.StatusConflict {
		t.Fatalf("128-char header status = %d, want 409 (handler ran)", rec.Code)
	}
	if calls.Load() != 3 {
		t.Fatalf("handler calls after 128-char header = %d, want 3", calls.Load())
	}
}

func TestWrap_PassesBodyThroughAndSkipsWithoutOrgOrRedis(t *testing.T) {
	t.Parallel()
	rds := sharedRDS(t)
	endpoint := "POST /console/api/projects"
	var gotBody string
	next := func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.WriteHeader(http.StatusOK)
	}
	// Nil Redis: pass-through, body intact.
	h := idempotency.Wrap(nil, endpoint, func(*http.Request) string { return "org_x" }, next)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, postRequest("/console/api/projects", `{"name":"raw-body"}`, map[string]string{idempotency.Header: "k"}))
	if rec.Code != http.StatusOK || gotBody != `{"name":"raw-body"}` {
		t.Fatalf("nil redis: status=%d body=%q", rec.Code, gotBody)
	}
	// Empty org: pass-through (no idempotency record).
	h = idempotency.Wrap(rds, endpoint, func(*http.Request) string { return "" }, next)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, postRequest("/console/api/projects", `{"name":"no-org"}`, map[string]string{idempotency.Header: "k"}))
	if rec.Code != http.StatusOK || gotBody != `{"name":"no-org"}` {
		t.Fatalf("empty org: status=%d body=%q", rec.Code, gotBody)
	}
	// Body is restored for the wrapped handler on the miss path too.
	org := testOrg()
	t.Cleanup(func() { _, _ = rds.DelCtx(context.Background(), idempotency.RedisKey(org, endpoint, "k-body")) })
	h = idempotency.Wrap(rds, endpoint, func(*http.Request) string { return org }, next)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, postRequest("/console/api/projects", `{"name":"kept"}`, map[string]string{idempotency.Header: "k-body"}))
	if rec.Code != http.StatusOK || gotBody != `{"name":"kept"}` {
		t.Fatalf("body not restored: status=%d body=%q", rec.Code, gotBody)
	}
}

func TestWrap_ConcurrentSameKeyRunsHandlerOnce(t *testing.T) {
	t.Parallel()
	rds := sharedRDS(t)
	org := testOrg()
	endpoint := "POST /console/api/projects"
	hdrs := map[string]string{idempotency.Header: "k-conc"}
	t.Cleanup(func() { _, _ = rds.DelCtx(context.Background(), idempotency.RedisKey(org, endpoint, "k-conc")) })

	var calls atomic.Int32
	inner := func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		time.Sleep(120 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"id":"prj_once"}`)
	}
	h := idempotency.Wrap(rds, endpoint, func(*http.Request) string { return org }, inner)

	const n = 6
	results := make(chan int, n)
	bodies := make(chan string, n)
	for i := 0; i < n; i++ {
		go func() {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, postRequest("/console/api/projects", `{"name":"p"}`, hdrs))
			results <- rec.Code
			bodies <- rec.Body.String()
		}()
	}
	created := 0
	for i := 0; i < n; i++ {
		code := <-results
		body := <-bodies
		if code == http.StatusCreated && body == `{"id":"prj_once"}` {
			created++
		}
	}
	if created < 2 {
		t.Fatalf("expected the original and at least one replayed response, got %d/6 created-201", created)
	}
	if calls.Load() != 1 {
		t.Fatalf("handler ran %d times under concurrent same-key requests, want 1", calls.Load())
	}
}

// The same Idempotency-Key on a different concrete path is a separate scope:
// it must not replay another resource's response.
func TestWrap_ScopesKeyToConcretePath(t *testing.T) {
	t.Parallel()
	rds := sharedRDS(t)
	org := testOrg()
	endpoint := "POST /console/api/projects/:id/keys"
	orgFn := func(*http.Request) string { return org }
	t.Cleanup(func() {
		_, _ = rds.DelCtx(context.Background(), idempotency.RedisKey(org, endpoint+" /console/api/projects/prj_a/keys", "same-key"), idempotency.RedisKey(org, endpoint+" /console/api/projects/prj_b/keys", "same-key"))
	})

	var calls atomic.Int32
	next := func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, r.URL.Path+":"+itoa(int(n)))
	}
	h := idempotency.Wrap(rds, endpoint, orgFn, next)
	hdrs := map[string]string{idempotency.Header: "same-key"}

	recA := httptest.NewRecorder()
	h.ServeHTTP(recA, postRequest("/console/api/projects/prj_a/keys", `{"name":"ci"}`, hdrs))
	recB := httptest.NewRecorder()
	h.ServeHTTP(recB, postRequest("/console/api/projects/prj_b/keys", `{"name":"ci"}`, hdrs))
	if calls.Load() != 2 {
		t.Fatalf("handler calls = %d, want 2 (different paths are different scopes)", calls.Load())
	}
	if recA.Body.String() != "/console/api/projects/prj_a/keys:1" || recB.Body.String() != "/console/api/projects/prj_b/keys:2" {
		t.Fatalf("bodies = %q / %q", recA.Body.String(), recB.Body.String())
	}
	// Same path replays within its own scope.
	recA2 := httptest.NewRecorder()
	h.ServeHTTP(recA2, postRequest("/console/api/projects/prj_a/keys", `{"name":"ci"}`, hdrs))
	if recA2.Body.String() != recA.Body.String() || calls.Load() != 2 {
		t.Fatalf("replay = %q calls=%d", recA2.Body.String(), calls.Load())
	}
}
