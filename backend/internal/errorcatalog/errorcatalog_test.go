package errorcatalog_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/errorcatalog"
	"github.com/poorCode/sass-platform/backend/internal/errorcatalog/cataloggen"
)

const contractDoc = "../../../docs/api/v1-contract.md"

func readContract(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(contractDoc)
	if err != nil {
		t.Fatalf("read %s: %v", contractDoc, err)
	}
	return b
}

func TestParseV1_ExtractsEveryRowOfTheErrorTable(t *testing.T) {
	t.Parallel()
	entries, err := cataloggen.ParseV1(readContract(t))
	if err != nil {
		t.Fatalf("ParseV1: %v", err)
	}
	if len(entries) != 23 {
		t.Fatalf("parsed %d entries, want 23 rows from docs/api/v1-contract.md §5.2", len(entries))
	}

	byCode := map[string]errorcatalog.Entry{}
	for _, e := range entries {
		if _, dup := byCode[e.Code]; dup {
			t.Fatalf("duplicate code %q", e.Code)
		}
		byCode[e.Code] = e
	}

	cases := []struct {
		code      string
		status    int
		typ       string
		retryable bool
		desc      string
	}{
		{"invalid_request", 400, "invalid_request_error", false, "请求格式错误"},
		{"context_length_exceeded", 400, "invalid_request_error", false, "输入超出模型上下文窗口"},
		{"missing_api_key", 401, "authentication_error", false, "缺少/格式错误的"},
		{"api_key_expired", 401, "authentication_error", false, "Key 已过期"},
		{"project_archived", 403, "permission_error", false, "项目已归档"},
		{"model_not_found", 404, "not_found_error", false, "模型不存在或未启用"},
		{"method_not_allowed", 405, "invalid_request_error", false, "路径存在但方法不对"},
		{"request_too_large", 413, "invalid_request_error", false, "请求体超过大小上限"},
		{"rate_limit_exceeded", 429, "rate_limit_error", true, "RPM 或 TPM 超限"},
		{"concurrency_limit_exceeded", 429, "rate_limit_error", true, "并发请求数超限"},
		{"quota_exceeded", 429, "rate_limit_error", false, "月度 token 额度用尽"},
		{"internal_error", 500, "server_error", true, "平台内部错误"},
		{"upstream_error", 502, "upstream_error", true, "上游"},
		{"service_unavailable", 503, "service_unavailable_error", true, "服务暂不可用"},
		{"upstream_timeout", 504, "upstream_timeout", true, "上游超时"},
	}
	for _, tc := range cases {
		e, ok := byCode[tc.code]
		if !ok {
			t.Errorf("code %q missing from parsed catalog", tc.code)
			continue
		}
		if e.Status != tc.status || e.Type != tc.typ {
			t.Errorf("%s: status/type = %d/%q, want %d/%q", tc.code, e.Status, e.Type, tc.status, tc.typ)
		}
		if e.Retryable != tc.retryable {
			t.Errorf("%s: Retryable = %v, want %v", tc.code, e.Retryable, tc.retryable)
		}
		if !strings.Contains(e.Description, tc.desc) {
			t.Errorf("%s: Description = %q, want substring %q", tc.code, e.Description, tc.desc)
		}
		if e.Action == "" {
			t.Errorf("%s: Action is empty", tc.code)
		}
	}
}

func TestGenerate_ProducesStableGoSourceWithEveryCode(t *testing.T) {
	t.Parallel()
	entries, err := cataloggen.ParseV1(readContract(t))
	if err != nil {
		t.Fatalf("ParseV1: %v", err)
	}
	first, err := cataloggen.GenerateGo(entries)
	if err != nil {
		t.Fatalf("GenerateGo: %v", err)
	}
	second, err := cataloggen.GenerateGo(entries)
	if err != nil {
		t.Fatalf("GenerateGo second: %v", err)
	}
	if string(first) != string(second) {
		t.Fatal("GenerateGo is not deterministic")
	}
	src := string(first)
	if !strings.Contains(src, "package errorcatalog") {
		t.Fatal("generated source missing package clause")
	}
	for _, e := range entries {
		if !strings.Contains(src, `"`+e.Code+`"`) {
			t.Errorf("generated source missing code %q", e.Code)
		}
	}
	if !strings.Contains(src, "DO NOT EDIT") {
		t.Fatal("generated source missing DO NOT EDIT marker")
	}
}

func TestVerify_CheckedInCatalogMatchesContractDoc(t *testing.T) {
	t.Parallel()
	doc := readContract(t)
	if err := cataloggen.Verify(string(doc), errorcatalog.GeneratedFile); err != nil {
		t.Fatalf("checked-in error catalog is stale; regenerate with `go run ./cmd/errorcatalog -out internal/errorcatalog/catalog_gen.go`: %v", err)
	}
}

func TestVerify_DetectsDrift(t *testing.T) {
	t.Parallel()
	doc := string(readContract(t))
	// Remove one row from the doc copy: the checked-in file now has a code the
	// doc no longer lists.
	modified := strings.Replace(doc, "| 504 | `upstream_timeout` | `upstream_timeout` | 上游超时；可重试 |\n", "", 1)
	if modified == doc {
		t.Fatal("test fixture failed to remove the upstream_timeout row")
	}
	if err := cataloggen.Verify(modified, errorcatalog.GeneratedFile); err == nil {
		t.Fatal("Verify did not detect drift after removing a row")
	}
}

func TestLookup_ReturnsEntryByCode(t *testing.T) {
	t.Parallel()
	e, ok := errorcatalog.Lookup("quota_exceeded")
	if !ok {
		t.Fatal("Lookup(quota_exceeded) not found in generated catalog")
	}
	if e.Status != 429 || e.Retryable {
		t.Fatalf("quota_exceeded = %+v, want 429 and non-retryable", e)
	}
	if _, ok := errorcatalog.Lookup("does_not_exist"); ok {
		t.Fatal("Lookup(does_not_exist) returned ok")
	}
}

func TestVerify_FileMissingIsError(t *testing.T) {
	t.Parallel()
	err := cataloggen.Verify(string(readContract(t)), filepath.Join(t.TempDir(), "missing.go"))
	if err == nil {
		t.Fatal("Verify with a missing file returned nil, want error")
	}
}

func TestAll_ReturnsContractOrderCopy(t *testing.T) {
	t.Parallel()
	all := errorcatalog.All()
	if len(all) != 23 {
		t.Fatalf("All() returned %d entries, want 23", len(all))
	}
	if all[0].Code != "invalid_request" || all[len(all)-1].Code != "upstream_timeout" {
		t.Fatalf("All() order = %q .. %q", all[0].Code, all[len(all)-1].Code)
	}
	// The returned slice is a copy: mutating it does not affect the catalog.
	all[0].Code = "mutated"
	if e, _ := errorcatalog.Lookup("invalid_request"); e.Code != "invalid_request" {
		t.Fatal("All() returned an aliased slice")
	}
}

// T-OBS-04: the web console's error-catalog.json (consumed by /docs and the
// call-record detail) is generated from the same contract table and must stay
// in sync (regenerate with `go run ./cmd/errorcatalog`).
func TestVerify_WebErrorCatalogJSONMatchesContractDoc(t *testing.T) {
	t.Parallel()
	const webCatalog = "../../../web/src/lib/error-catalog.json"
	doc := readContract(t)
	if err := cataloggen.VerifyJSON(string(doc), webCatalog); err != nil {
		t.Fatalf("web error catalog is stale; regenerate with `go run ./cmd/errorcatalog -json-out ../web/src/lib/error-catalog.json`: %v", err)
	}
	got, err := os.ReadFile(webCatalog)
	if err != nil {
		t.Fatalf("read %s: %v", webCatalog, err)
	}
	entries, err := cataloggen.ParseV1(doc)
	if err != nil {
		t.Fatal(err)
	}
	var decoded []struct {
		Code  string `json:"code"`
		Retry bool   `json:"retryable"`
	}
	if err := json.Unmarshal(got, &decoded); err != nil {
		t.Fatalf("web catalog is not valid JSON: %v", err)
	}
	if len(decoded) != len(entries) {
		t.Fatalf("web catalog has %d entries, contract has %d", len(decoded), len(entries))
	}
	for i, e := range entries {
		if decoded[i].Code != e.Code || decoded[i].Retry != e.Retryable {
			t.Errorf("entry %d = %+v, want code=%s retryable=%v", i, decoded[i], e.Code, e.Retryable)
		}
	}
}
