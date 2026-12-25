// Package probe implements the daily model catalog / Router health probe
// (docs/data/model-catalog.md §5, T-CAT-04):
//
//   - for every `active` model in the models table send a minimal probe
//     request to the Router (chat models: POST /v1/chat/completions with
//     max_completion_tokens=1 and the model's router_model_id; embeddings:
//     POST /v1/embeddings with a tiny input);
//   - a non-2xx response or transport error is a catalog/Router mismatch:
//     alert via the Observer and log to the operational log;
//   - the probe never runs on the request path; the catalog stays the single
//     public source of truth.
package probe

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/zeromicro/go-zero/core/logc"
)

// Config configures the catalog probe.
type Config struct {
	// Endpoints are the Router base URLs (round-robin).
	Endpoints []string
	// ServiceToken / TokenHeader are the internal Router credentials.
	ServiceToken string
	TokenHeader  string
	// Timeout bounds each probe request (default 10s).
	Timeout time.Duration
	// Observer receives a Mismatch for every model whose probe failed
	// (optional; also logged).
	Observer func(Mismatch)
}

// Mismatch describes one catalog/Router inconsistency.
type Mismatch struct {
	ModelID       string
	ModelName     string
	RouterModelID string
	// Reason is a short platform-generated description (never the upstream
	// body).
	Reason string
	// HTTPStatus is the Router status (0 on transport error).
	HTTPStatus int
}

// Report summarises one Run.
type Report struct {
	Checked    int
	OK         int
	Mismatched int
	Mismatches []Mismatch
}

// Prober runs the catalog probe.
type Prober struct {
	db     *sql.DB
	cfg    Config
	client *http.Client
}

// New builds a Prober over db and the configured Router endpoints.
func New(db *sql.DB, cfg Config) *Prober {
	if cfg.TokenHeader == "" {
		cfg.TokenHeader = "X-Platform-Service-Token"
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 10 * time.Second
	}
	return &Prober{
		db:     db,
		cfg:    cfg,
		client: &http.Client{Timeout: cfg.Timeout},
	}
}

type activeModel struct {
	id, modelName, routerModelID string
	modalities                   []string
}

// Run probes every active model once and returns the report. A database error
// fails the run; individual probe failures are mismatches.
func (p *Prober) Run(ctx context.Context) (Report, error) {
	var rep Report
	if p.db == nil {
		return rep, fmt.Errorf("probe: nil database")
	}
	rows, err := p.db.QueryContext(ctx,
		`SELECT id, model_name, router_model_id, modalities FROM models WHERE status = 'active' ORDER BY model_name`)
	if err != nil {
		return rep, fmt.Errorf("probe: list active models: %w", err)
	}
	var models []activeModel
	for rows.Next() {
		var m activeModel
		var mods string
		if err := rows.Scan(&m.id, &m.modelName, &m.routerModelID, &mods); err != nil {
			rows.Close()
			return rep, fmt.Errorf("probe: scan model: %w", err)
		}
		m.modalities = parsePGTextArray(mods)
		models = append(models, m)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return rep, fmt.Errorf("probe: iterate models: %w", err)
	}
	rows.Close()

	for i, m := range models {
		if err := ctx.Err(); err != nil {
			return rep, err
		}
		rep.Checked++
		status, err := p.probeOne(ctx, m, i)
		if err == nil {
			rep.OK++
			continue
		}
		mm := Mismatch{
			ModelID:       m.id,
			ModelName:     m.modelName,
			RouterModelID: m.routerModelID,
			Reason:        err.Error(),
			HTTPStatus:    status,
		}
		rep.Mismatched++
		rep.Mismatches = append(rep.Mismatches, mm)
		logc.Errorw(ctx, "usage probe: catalog/Router mismatch",
			logc.Field("model_id", m.id),
			logc.Field("model_name", m.modelName),
			logc.Field("router_model_id", m.routerModelID),
			logc.Field("http_status", status),
			logc.Field("reason", mm.Reason))
		if p.cfg.Observer != nil {
			p.cfg.Observer(mm)
		}
	}
	return rep, nil
}

func (p *Prober) probeOne(ctx context.Context, m activeModel, idx int) (int, error) {
	if len(p.cfg.Endpoints) == 0 {
		return 0, fmt.Errorf("no router endpoints configured")
	}
	base, path, body := p.cfg.Endpoints[idx%len(p.cfg.Endpoints)], "/v1/chat/completions", ""
	if isEmbeddings(m) {
		path = "/v1/embeddings"
		payload, _ := json.Marshal(map[string]any{"model": m.routerModelID, "input": "probe"})
		body = string(payload)
	} else {
		payload, _ := json.Marshal(map[string]any{
			"model":                 m.routerModelID,
			"messages":              []map[string]any{{"role": "user", "content": "ping"}},
			"max_completion_tokens": 1,
		})
		body = string(payload)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(base, "/")+path, bytes.NewBufferString(body))
	if err != nil {
		return 0, fmt.Errorf("build probe request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if p.cfg.ServiceToken != "" {
		req.Header.Set(p.cfg.TokenHeader, p.cfg.ServiceToken)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("router unreachable")
	}
	defer resp.Body.Close()
	// Drain a bounded amount so the connection can be reused.
	buf := make([]byte, 4096)
	for {
		n, rerr := resp.Body.Read(buf)
		if n == 0 || rerr != nil {
			break
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return resp.StatusCode, fmt.Errorf("router returned HTTP %d for active model", resp.StatusCode)
	}
	return resp.StatusCode, nil
}

func isEmbeddings(m activeModel) bool {
	for _, mod := range m.modalities {
		if strings.EqualFold(strings.TrimSpace(mod), "embeddings") {
			return true
		}
	}
	return false
}

// parsePGTextArray parses a PostgreSQL text[] literal such as
// `{text,embeddings}` (and quoted elements).
func parsePGTextArray(s string) []string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}") {
		s = s[1 : len(s)-1]
	}
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		p = strings.Trim(p, `"`)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}
