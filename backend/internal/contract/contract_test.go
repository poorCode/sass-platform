// Package contract loads the byte-level golden fixtures under
// backend/testdata/golden and checks the .api contracts against the endpoint
// tables in docs/api/console-api.md §2 and docs/architecture/ops-console.md
// §4.2 (IMP-04 acceptance).
//
// The assertions here are intentionally structural (valid JSON, valid SSE
// frames, valid error envelope, header/status lines); the behavioural
// assertions for each endpoint are added by the tickets that implement them
// (IMP-05..08, IMP-10, IMP-15).
package contract_test

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/contract"
)

const (
	goldenDir = contract.GoldenDir
	repoRoot  = "../../.."
)

// ---------------------------------------------------------------------------
// Golden fixture loading (via internal/contract)
// ---------------------------------------------------------------------------

type fixture = contract.Fixture

func loadDir(t *testing.T, sub string) []fixture {
	t.Helper()
	fs, err := contract.LoadDir(sub)
	if err != nil {
		t.Fatalf("load golden dir %s: %v", sub, err)
	}
	return fs
}

func TestGolden_DirectoriesExistWithFixtures(t *testing.T) {
	t.Parallel()
	for _, sub := range []string{"v1", "console", "ops"} {
		fs := loadDir(t, sub)
		if len(fs) == 0 {
			t.Errorf("golden dir %s has no fixtures", sub)
		}
	}
}

func TestGolden_V1FixturesCoverRequiredShapes(t *testing.T) {
	t.Parallel()
	fs := loadDir(t, "v1")
	names := map[string]bool{}
	for _, f := range fs {
		names[filepath.Base(f.Rel)] = true
	}
	for _, required := range []string{
		"error_envelope_400.json",
		"error_429_rate_limit.json",
		"error_429_headers.txt",
		"sse_stream.txt",
		"sse_mid_error_frame.txt",
		"models_list.json",
		"chat_completion.json",
	} {
		if !names[required] {
			t.Errorf("missing v1 golden fixture %s", required)
		}
	}
}

func TestGolden_JSONFixturesAreValidAndShaped(t *testing.T) {
	t.Parallel()
	envelopeKeys := []string{"message", "type", "param", "code", "request_id"}
	for _, sub := range []string{"v1", "console", "ops"} {
		for _, f := range loadDir(t, sub) {
			if !strings.HasSuffix(f.Rel, ".json") {
				continue
			}
			t.Run(f.Rel, func(t *testing.T) {
				var v any
				if err := json.Unmarshal(f.Body, &v); err != nil {
					t.Fatalf("invalid JSON: %v", err)
				}
				// Any fixture with a top-level error object (error_envelope_*,
				// error_429_rate_limit, ...) must carry every envelope field,
				// including param and request_id even when null.
				if m, ok := v.(map[string]any); ok {
					if _, hasError := m["error"]; hasError {
						errObj, ok := m["error"].(map[string]any)
						if !ok {
							t.Fatalf("error is not an object")
						}
						for _, k := range envelopeKeys {
							if _, ok := errObj[k]; !ok {
								t.Errorf("error envelope missing key %q", k)
							}
						}
					}
				}
				// Golden fixtures never embed credential-like content; the
				// create-key fixture uses an obviously non-key placeholder.
				raw := string(f.Body)
				for _, banned := range []string{"Bearer ", "password", "Cookie"} {
					if strings.Contains(raw, banned) {
						t.Errorf("fixture contains credential-like content %q", banned)
					}
				}
				if strings.Contains(raw, "sk-") && !strings.Contains(raw, "sk-PLACEHOLDER") {
					t.Errorf("fixture embeds a key-shaped sk- value; use a non-key placeholder")
				}
			})
		}
	}
}

func TestGolden_ChatCompletionShape(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile(filepath.Join(goldenDir, "v1/chat_completion.json"))
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Object  string `json:"object"`
		Model   string `json:"model"`
		Choices []struct {
			Index   int            `json:"index"`
			Message map[string]any `json:"message"`
		} `json:"choices"`
		Usage map[string]int `json:"usage"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	if v.Object != "chat.completion" || len(v.Choices) == 0 || v.Usage["total_tokens"] == 0 {
		t.Fatalf("chat.completion shape invalid: %+v", v)
	}
	if v.Choices[0].Message["role"] != "assistant" {
		t.Errorf("first choice message role = %v, want assistant", v.Choices[0].Message["role"])
	}
}

func TestGolden_SSEFixturesAreWellFormed(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"v1/sse_stream.txt", "v1/sse_mid_error_frame.txt"} {
		b, err := os.ReadFile(filepath.Join(goldenDir, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		frames := 0
		sawDone := false
		sawError := false
		sc := bufio.NewScanner(strings.NewReader(string(b)))
		for sc.Scan() {
			line := sc.Text()
			if line == "" {
				continue
			}
			if !strings.HasPrefix(line, "data: ") {
				t.Fatalf("%s: SSE line %q is not a data-only frame (no event: field allowed)", name, line)
			}
			payload := strings.TrimPrefix(line, "data: ")
			frames++
			if payload == "[DONE]" {
				sawDone = true
				continue
			}
			var v map[string]any
			if err := json.Unmarshal([]byte(payload), &v); err != nil {
				t.Fatalf("%s: frame is not valid JSON: %v", name, err)
			}
			if _, ok := v["error"]; ok {
				sawError = true
			}
		}
		if err := sc.Err(); err != nil {
			t.Fatalf("%s: scan: %v", name, err)
		}
		if frames == 0 {
			t.Fatalf("%s: no frames", name)
		}
		if name == "v1/sse_stream.txt" && !sawDone {
			t.Errorf("%s: missing data: [DONE] terminator", name)
		}
		if name == "v1/sse_mid_error_frame.txt" && (sawDone || !sawError) {
			t.Errorf("%s: mid-stream error must be an error frame and must NOT end with [DONE]", name)
		}
	}
}

func TestGolden_429HeadersFixture(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile(filepath.Join(goldenDir, "v1/error_429_headers.txt"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	if !strings.HasPrefix(text, "HTTP/1.1 429 ") {
		t.Fatalf("429 fixture does not start with the status line:\n%s", text)
	}
	for _, h := range []string{
		"Retry-After: 12",
		"retry-after-ms: 12345",
		"x-should-retry: true",
		"x-ratelimit-limit-requests: 600",
		"x-ratelimit-remaining-requests: 0",
		"x-ratelimit-reset-requests: 12s",
		"Content-Type: application/json",
	} {
		if !strings.Contains(text, h+"\n") {
			t.Errorf("429 fixture missing header line %q", h)
		}
	}
}

func TestGolden_ModelListShape(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile(filepath.Join(goldenDir, "v1/models_list.json"))
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Object string `json:"object"`
		Data   []struct {
			ID      string `json:"id"`
			Object  string `json:"object"`
			Created int64  `json:"created"`
			OwnedBy string `json:"owned_by"`
		} `json:"data"`
		FirstID string `json:"first_id"`
		LastID  string `json:"last_id"`
		HasMore *bool  `json:"has_more"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	if v.Object != "list" || len(v.Data) == 0 || v.HasMore == nil {
		t.Fatalf("models list shape invalid: %+v", v)
	}
	for _, m := range v.Data {
		if m.Object != "model" || m.ID == "" || m.OwnedBy == "" || m.Created == 0 {
			t.Errorf("model entry invalid: %+v", m)
		}
	}
	if v.FirstID != v.Data[0].ID || v.LastID != v.Data[len(v.Data)-1].ID {
		t.Errorf("first_id/last_id = %q/%q do not match data", v.FirstID, v.LastID)
	}
}

func TestGolden_PaginationFixturesCarryItemsAndNextCursor(t *testing.T) {
	t.Parallel()
	for _, name := range []string{
		"console/keys_list_page.json",
		"console/audit_events_page.json",
		"ops/models_list_page.json",
	} {
		b, err := os.ReadFile(filepath.Join(goldenDir, name))
		if err != nil {
			t.Fatal(err)
		}
		var v map[string]json.RawMessage
		if err := json.Unmarshal(b, &v); err != nil {
			t.Fatal(err)
		}
		if _, ok := v["items"]; !ok {
			t.Errorf("%s: missing items", name)
		}
		if _, ok := v["next_cursor"]; !ok {
			t.Errorf("%s: missing next_cursor (must be present even when null)", name)
		}
	}
}

// ---------------------------------------------------------------------------
// Endpoint parity: .api handlers vs docs tables
// ---------------------------------------------------------------------------

// docEndpoint is one (method, path) row parsed from a contract doc.
type docEndpoint struct {
	Method string
	Path   string
}

// parseMarkdownEndpoints extracts `| METHOD | `/path` | ... |` rows from a
// section of a doc. Paths are normalised to leading "/" and no trailing slash.
func parseMarkdownEndpoints(t *testing.T, section string) []docEndpoint {
	t.Helper()
	rowRe := regexp.MustCompile("^\\|\\s*(GET|POST|PATCH|PUT|DELETE)\\s*\\|\\s*`([^`]+)`")
	var out []docEndpoint
	for _, line := range strings.Split(section, "\n") {
		m := rowRe.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		out = append(out, docEndpoint{Method: m[1], Path: normalisePath(m[2])})
	}
	return out
}

func normalisePath(p string) string {
	p = strings.TrimSpace(p)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return strings.TrimSuffix(p, "/")
}

// parseAPIHandlers extracts (METHOD, prefix+path) pairs from a .api file.
// It understands `prefix: /x`, `get|post|patch|put|delete /path` route lines,
// and ignores the `@handler` line itself.
func parseAPIHandlers(t *testing.T, path string) []docEndpoint {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var out []docEndpoint
	prefix := ""
	routeRe := regexp.MustCompile("^\\s*(get|post|patch|put|delete)\\s+(\\S+)")
	prefixRe := regexp.MustCompile(`^\s*prefix:\s*(\S+)`)
	for _, line := range strings.Split(string(b), "\n") {
		if m := prefixRe.FindStringSubmatch(line); m != nil {
			prefix = normalisePath(m[1])
			continue
		}
		if m := routeRe.FindStringSubmatch(line); m != nil {
			full := prefix + normalisePath(m[2])
			out = append(out, docEndpoint{Method: strings.ToUpper(m[1]), Path: full})
		}
	}
	return out
}

func endpointKey(e docEndpoint) string { return e.Method + " " + e.Path }

// TestConsoleEndpoints_ParityWithDoc asserts the console-api .api contract
// matches docs/api/console-api.md §2 one-to-one (health probes excluded).
func TestConsoleEndpoints_ParityWithDoc(t *testing.T) {
	t.Parallel()
	docBytes, err := os.ReadFile(filepath.Join(repoRoot, "docs/api/console-api.md"))
	if err != nil {
		t.Fatal(err)
	}
	doc := string(docBytes)
	start := strings.Index(doc, "## 2. 端点清单")
	end := strings.Index(doc, "## 3. ")
	if start < 0 || end < 0 || end <= start {
		t.Fatal("cannot locate §2 endpoint table in docs/api/console-api.md")
	}
	assertParity(t, "/console/api", parseMarkdownEndpoints(t, doc[start:end]),
		parseAPIHandlers(t, filepath.Join(repoRoot, "backend/console-api/console-api.api")), 46)
}

// TestOpsEndpoints_ParityWithDoc asserts the ops-api .api contract matches
// docs/architecture/ops-console.md §4.2 one-to-one (health probes excluded).
func TestOpsEndpoints_ParityWithDoc(t *testing.T) {
	t.Parallel()
	docBytes, err := os.ReadFile(filepath.Join(repoRoot, "docs/architecture/ops-console.md"))
	if err != nil {
		t.Fatal(err)
	}
	doc := string(docBytes)
	start := strings.Index(doc, "### 4.2 端点清单")
	end := strings.Index(doc, "### 4.3")
	if start < 0 || end < 0 || end <= start {
		t.Fatal("cannot locate §4.2 endpoint table in docs/architecture/ops-console.md")
	}
	assertParity(t, "/ops/api", parseMarkdownEndpoints(t, doc[start:end]),
		parseAPIHandlers(t, filepath.Join(repoRoot, "backend/ops-api/ops-api.api")), 22)
}

// assertParity compares documented (prefix-relative) endpoints with the .api
// routes, which carry the service prefix (docs list paths relative to it).
func assertParity(t *testing.T, prefix string, doc, api []docEndpoint, wantCount int) {
	t.Helper()
	for i := range doc {
		doc[i].Path = prefix + doc[i].Path
	}
	// Drop health probes from the .api side: not part of the documented API.
	filtered := make([]docEndpoint, 0, len(api))
	for _, e := range api {
		if e.Path == "/healthz" || e.Path == "/readyz" {
			continue
		}
		filtered = append(filtered, e)
	}
	if len(doc) != wantCount {
		t.Errorf("doc has %d endpoints, want %d (update the doc parser or the count)", len(doc), wantCount)
	}
	if len(filtered) != wantCount {
		t.Errorf(".api has %d non-health endpoints, want %d", len(filtered), wantCount)
	}
	docSet := map[string]bool{}
	for _, e := range doc {
		docSet[endpointKey(e)] = true
	}
	apiSet := map[string]bool{}
	for _, e := range filtered {
		apiSet[endpointKey(e)] = true
	}
	var missing, extra []string
	for k := range docSet {
		if !apiSet[k] {
			missing = append(missing, k)
		}
	}
	for k := range apiSet {
		if !docSet[k] {
			extra = append(extra, k)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	if len(missing) > 0 {
		t.Errorf("endpoints in doc but missing from .api: %v", missing)
	}
	if len(extra) > 0 {
		t.Errorf("endpoints in .api but not in doc: %v", extra)
	}
}

func TestGolden_ConsoleModelsAndCallRecordDetailShape(t *testing.T) {
	t.Parallel()
	models, err := os.ReadFile(filepath.Join(goldenDir, "console/models_list.json"))
	if err != nil {
		t.Fatal(err)
	}
	var ml struct {
		Items []struct {
			ID        string `json:"id"`
			ModelName string `json:"model_name"`
			Provider  string `json:"provider"`
			Price     struct {
				InputPrice int64 `json:"input_price"`
			} `json:"price"`
		} `json:"items"`
		NextCursor *string `json:"next_cursor"`
	}
	if err := json.Unmarshal(models, &ml); err != nil {
		t.Fatal(err)
	}
	if len(ml.Items) == 0 || ml.Items[0].ID != ml.Items[0].ModelName || ml.Items[0].Price.InputPrice == 0 {
		t.Fatalf("console models fixture shape invalid: %+v", ml)
	}
	if strings.Contains(string(models), "router_model_id") {
		t.Error("console models fixture must not expose router_model_id")
	}
	if ml.NextCursor != nil {
		t.Errorf("console models next_cursor = %v, want null", ml.NextCursor)
	}

	detail, err := os.ReadFile(filepath.Join(goldenDir, "console/call_record_detail.json"))
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		Record struct {
			RequestID string  `json:"request_id"`
			TTFTMs    *int    `json:"ttft_ms"`
			UsageNote *string `json:"usage_note"`
		} `json:"record"`
		UsageEventFound bool `json:"usage_event_found"`
		UsageEvent      struct {
			RequestID string `json:"request_id"`
			Found     bool   `json:"found"`
		} `json:"usage_event"`
	}
	if err := json.Unmarshal(detail, &d); err != nil {
		t.Fatal(err)
	}
	if d.Record.RequestID == "" || !d.UsageEventFound || d.UsageEvent.RequestID != d.Record.RequestID || !d.UsageEvent.Found {
		t.Fatalf("call record detail fixture shape invalid: %+v", d)
	}
}

// IMP-07 golden shapes: the key-created response returns the plaintext once
// (placeholder only in fixtures), the project item shape and the new error
// envelopes carry the console codes.
func TestGolden_ConsoleProjectAndKeyCreatedShapes(t *testing.T) {
	t.Parallel()
	created, err := os.ReadFile(filepath.Join(goldenDir, "console/keys_create_secret_once.json"))
	if err != nil {
		t.Fatal(err)
	}
	var kc struct {
		Key struct {
			ID     string `json:"id"`
			Name   string `json:"name"`
			Last4  string `json:"last4"`
			Status string `json:"status"`
		} `json:"key"`
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal(created, &kc); err != nil {
		t.Fatal(err)
	}
	if kc.Key.ID == "" || kc.Key.Name == "" || kc.Key.Status != "active" || len(kc.Key.Last4) != 4 || !strings.HasPrefix(kc.Secret, "sk-PLACEHOLDER") {
		t.Fatalf("keys_create_secret_once fixture invalid: %+v", kc)
	}
	for _, forbidden := range []string{"key_hash", "\"hash\"", "key_hash\""} {
		if strings.Contains(string(created), forbidden) {
			t.Errorf("key created fixture exposes %q", forbidden)
		}
	}

	list, err := os.ReadFile(filepath.Join(goldenDir, "console/keys_list_page.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(list), "secret") || strings.Contains(string(list), "sk-") {
		t.Error("keys_list_page fixture must not contain a secret")
	}

	proj, err := os.ReadFile(filepath.Join(goldenDir, "console/project_item.json"))
	if err != nil {
		t.Fatal(err)
	}
	var pi struct {
		ID         string  `json:"id"`
		Name       string  `json:"name"`
		Status     string  `json:"status"`
		CreatedAt  string  `json:"created_at"`
		UpdatedAt  string  `json:"updated_at"`
		ArchivedAt *string `json:"archived_at"`
	}
	if err := json.Unmarshal(proj, &pi); err != nil {
		t.Fatal(err)
	}
	if pi.ID == "" || pi.Name == "" || pi.Status != "active" || pi.CreatedAt == "" || pi.UpdatedAt == "" || pi.ArchivedAt != nil {
		t.Fatalf("project_item fixture invalid: %+v", pi)
	}

	envelopes := map[string]string{
		"console/error_envelope_409_project_archived.json":         "project_archived",
		"console/error_envelope_409_idempotency_conflict.json":     "idempotency_conflict",
		"console/error_envelope_409_invalid_state_transition.json": "invalid_state_transition",
	}
	for name, code := range envelopes {
		b, err := os.ReadFile(filepath.Join(goldenDir, name))
		if err != nil {
			t.Errorf("missing golden %s: %v", name, err)
			continue
		}
		var env struct {
			Error struct {
				Message string  `json:"message"`
				Type    string  `json:"type"`
				Param   *string `json:"param"`
				Code    string  `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal(b, &env); err != nil {
			t.Errorf("%s invalid JSON: %v", name, err)
			continue
		}
		if env.Error.Code != code || env.Error.Message == "" || env.Error.Type == "" || env.Error.Param != nil {
			t.Errorf("%s envelope = %+v, want code %q with null param", name, env.Error, code)
		}
	}
}

// IMP-08 golden: the console error-code table (docs/api/console-api.md §5) is
// mirrored by testdata/golden/console/error_codes.json and the runtime
// apperror mapping agrees row by row (status, type, code).
func TestGolden_ConsoleErrorCodeTableMatchesDocAndApperror(t *testing.T) {
	t.Parallel()
	docBytes, err := os.ReadFile(filepath.Join(repoRoot, "docs/api/console-api.md"))
	if err != nil {
		t.Fatal(err)
	}
	doc := string(docBytes)
	start := strings.Index(doc, "## 5. 错误码")
	end := strings.Index(doc, "## 6. ")
	if start < 0 || end < 0 || end <= start {
		t.Fatal("cannot locate §5 error table in docs/api/console-api.md")
	}
	rowRe := regexp.MustCompile("^\\|\\s*(\\d{3})\\s*\\|\\s*`([^`]+)`\\s*\\|\\s*`([^`]+)`\\s*\\|")
	type row struct {
		Status int
		Type   string
		Code   string
	}
	var want []row
	for _, line := range strings.Split(doc[start:end], "\n") {
		m := rowRe.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		st, _ := strconv.Atoi(m[1])
		want = append(want, row{Status: st, Type: m[2], Code: m[3]})
	}
	if len(want) == 0 {
		t.Fatal("no error rows parsed from docs/api/console-api.md §5")
	}

	raw, err := os.ReadFile(filepath.Join(goldenDir, "console/error_codes.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Codes []struct {
			HTTPStatus  int    `json:"http_status"`
			Type        string `json:"type"`
			Code        string `json:"code"`
			Description string `json:"description"`
		} `json:"codes"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture.Codes) != len(want) {
		t.Fatalf("golden error_codes has %d rows, doc table has %d", len(fixture.Codes), len(want))
	}
	for i, w := range want {
		got := fixture.Codes[i]
		if got.HTTPStatus != w.Status || got.Type != w.Type || got.Code != w.Code || got.Description == "" {
			t.Errorf("golden row %d = %+v, want %+v", i, got, w)
		}
		e := apperror.New(w.Code, "")
		if e.Status != w.Status || e.Type != w.Type || e.Code != w.Code {
			t.Errorf("apperror.New(%q) = {%d %q %q}, want {%d %q %q}", w.Code, e.Status, e.Type, e.Code, w.Status, w.Type, w.Code)
		}
	}
}
