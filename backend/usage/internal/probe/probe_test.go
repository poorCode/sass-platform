package probe_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/dbtest"
	"github.com/poorCode/sass-platform/backend/usage/internal/probe"
)

type signalRecorder struct {
	mu      sync.Mutex
	signals []probe.Mismatch
}

func (r *signalRecorder) Observe(m probe.Mismatch) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.signals = append(r.signals, m)
}

func (r *signalRecorder) all() []probe.Mismatch {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]probe.Mismatch(nil), r.signals...)
}

// T-CAT-04: daily catalog probe sends a minimal request to the Router for
// every active model; a mismatch (Router 404 / error) alerts + logs; the
// catalog is never queried in the request path.
func TestProbe_ChecksActiveModelsAgainstRouter(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	ctx := context.Background()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO models (id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens, status)
			VALUES ('mdl_ok', 'gpt-ok', 'openai', 'openai/gpt-ok', '{text}', 128000, 4096, 'active')`, nil},
		{`INSERT INTO models (id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens, status)
			VALUES ('mdl_missing', 'gpt-missing', 'openai', 'openai/gpt-missing', '{text}', 128000, 4096, 'active')`, nil},
		{`INSERT INTO models (id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens, status)
			VALUES ('mdl_emb', 'emb-ok', 'internal', 'internal/emb-ok', '{embeddings}', 8192, 512, 'active')`, nil},
		{`INSERT INTO models (id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens, status)
			VALUES ('mdl_disabled', 'off', 'openai', 'openai/off', '{text}', 128000, 4096, 'disabled')`, nil},
		{`INSERT INTO models (id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens, status)
			VALUES ('mdl_dep', 'dep', 'openai', 'openai/dep', '{text}', 128000, 4096, 'deprecated')`, nil},
	} {
		if _, err := db.Exec(q.sql, q.args...); err != nil {
			t.Fatalf("seed model: %v", err)
		}
	}
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Model string `json:"model"`
		}
		_ = json.Unmarshal(body, &req)
		mu.Lock()
		seen = append(seen, r.URL.Path+"|"+req.Model+"|"+r.Header.Get("X-Platform-Service-Token"))
		mu.Unlock()
		if req.Model == "openai/gpt-missing" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"type":"not_found_error","code":"model_not_found","message":"not found"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-probe","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
	}))
	defer srv.Close()

	rec := &signalRecorder{}
	p := probe.New(db, probe.Config{
		Endpoints:    []string{srv.URL},
		ServiceToken: "svc-token",
		TokenHeader:  "X-Platform-Service-Token",
		Observer:     rec.Observe,
	})
	rep, err := p.Run(ctx)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if rep.Checked != 3 || rep.OK != 2 || rep.Mismatched != 1 {
		t.Fatalf("report = %+v, want checked 3 ok 2 mismatched 1", rep)
	}
	if len(seen) != 3 {
		t.Fatalf("router requests = %v, want 3 (active models only)", seen)
	}
	// Disabled/deprecated models are not probed.
	for _, s := range seen {
		if s == "/v1/chat/completions|openai/off|svc-token" || s == "/v1/chat/completions|openai/dep|svc-token" {
			t.Fatalf("probed a non-active model: %v", seen)
		}
	}
	// Embeddings model uses the embeddings endpoint.
	foundEmb := false
	for _, s := range seen {
		if s == "/v1/embeddings|internal/emb-ok|svc-token" {
			foundEmb = true
		}
	}
	if !foundEmb {
		t.Fatalf("embeddings model not probed on /v1/embeddings: %v", seen)
	}
	ms := rec.all()
	if len(ms) != 1 || ms[0].ModelName != "gpt-missing" || ms[0].Reason == "" {
		t.Fatalf("mismatches = %+v", ms)
	}
}

// Router unreachable / 5xx marks active models as mismatched and does not
// fail the whole probe.
func TestProbe_RouterErrorIsMismatch(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	if _, err := db.Exec(`INSERT INTO models (id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens, status)
		VALUES ('mdl_a', 'm-a', 'openai', 'openai/m-a', '{text}', 128000, 4096, 'active')`); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	rec := &signalRecorder{}
	p := probe.New(db, probe.Config{Endpoints: []string{srv.URL}, Observer: rec.Observe})
	rep, err := p.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if rep.Mismatched != 1 || len(rec.all()) != 1 {
		t.Fatalf("report = %+v mismatches = %+v", rep, rec.all())
	}
}

// The HTTP probe sends a minimal request with the service token and
// max_completion_tokens: 1 (internal audit: never echoes prompts).
func TestProbe_MinimalRequestShape(t *testing.T) {
	db, _ := dbtest.TempDB(t)
	if _, err := db.Exec(`INSERT INTO models (id, model_name, provider, router_model_id, modalities, context_window, max_output_tokens, status)
		VALUES ('mdl_a', 'm-a', 'openai', 'openai/m-a', '{text}', 128000, 4096, 'active')`); err != nil {
		t.Fatal(err)
	}
	var gotBody map[string]any
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("X-Platform-Service-Token")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	p := probe.New(db, probe.Config{Endpoints: []string{srv.URL}, ServiceToken: "tok", TokenHeader: "X-Platform-Service-Token"})
	if _, err := p.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if gotAuth != "tok" {
		t.Fatalf("service token = %q", gotAuth)
	}
	if gotBody["model"] != "openai/m-a" {
		t.Fatalf("probe model = %v (want router_model_id)", gotBody["model"])
	}
	if gotBody["max_completion_tokens"] != float64(1) {
		t.Fatalf("max_completion_tokens = %v, want 1 (minimal probe)", gotBody["max_completion_tokens"])
	}
}
