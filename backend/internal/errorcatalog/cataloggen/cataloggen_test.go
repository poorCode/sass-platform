package cataloggen_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/errorcatalog/cataloggen"
)

const doc = `### 5.2 平台错误码表

| HTTP | ` + "`type`" + ` | ` + "`code`" + ` | 含义 / 开发者动作 |
|---|---|---|---|
| 400 | ` + "`invalid_request_error`" + ` | ` + "`invalid_request`" + ` | 请求格式错误；修正后重试 |
| 429 | ` + "`rate_limit_error`" + ` | ` + "`quota_exceeded`" + ` | 月度 token 额度用尽；**重试无意义**（` + "`x-should-retry: false`" + `），次月 UTC 1 日重置 |
| 500 | ` + "`server_error`" + ` | ` + "`internal_error`" + ` | 平台内部错误；可重试 |

## 6. 下一节
`

func TestParseV1_ParsesRowsAndStopsAtNextHeading(t *testing.T) {
	t.Parallel()
	entries, err := cataloggen.ParseV1([]byte(doc))
	if err != nil {
		t.Fatalf("ParseV1: %v", err)
	}
	if len(entries) != 3 {
		t.Fatalf("got %d entries, want 3", len(entries))
	}
	byCode := map[string]cataloggen.Entry{}
	for _, e := range entries {
		byCode[e.Code] = e
	}
	// Curated action wins for quota_exceeded.
	if got := byCode["quota_exceeded"].Action; got != "本月额度用尽，重试无意义；联系平台调整或等下月 UTC 1 日重置" {
		t.Errorf("quota_exceeded action = %q", got)
	}
	if byCode["quota_exceeded"].Retryable {
		t.Error("quota_exceeded must not be retryable")
	}
	if !byCode["invalid_request"].Retryable == false {
		t.Error("invalid_request must not be retryable")
	}
	if byCode["internal_error"].Description != "平台内部错误；可重试" {
		t.Errorf("description kept markdown/bold: %q", byCode["internal_error"].Description)
	}
}

func TestParseV1_ErrorsOnMalformedOrMissing(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		doc  string
		want string
	}{
		{"missing heading", "# nothing here", "not found"},
		{"empty table", "### 5.2 平台错误码表\n\n| HTTP | `type` | `code` | 含义 |\n|---|---|---|---|\n", "no error rows"},
		{"bad status", "### 5.2 平台错误码表\n\n| HTTP | `type` | `code` | 含义 |\n|---|---|---|---|\n| abc | `t` | `c` | d |\n", "bad status"},
		{"duplicate code", "### 5.2 平台错误码表\n\n| HTTP | `type` | `code` | 含义 |\n|---|---|---|---|\n| 400 | `t` | `c` | d |\n| 400 | `t` | `c` | d |\n", "duplicate code"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := cataloggen.ParseV1([]byte(tc.doc))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ParseV1 error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestGenerateGo_RejectsEmptyAndIsDeterministic(t *testing.T) {
	t.Parallel()
	if _, err := cataloggen.GenerateGo(nil); err == nil {
		t.Fatal("GenerateGo(nil) returned nil error")
	}
	entries, err := cataloggen.ParseV1([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	a, err := cataloggen.GenerateGo(entries)
	if err != nil {
		t.Fatalf("GenerateGo: %v", err)
	}
	b, _ := cataloggen.GenerateGo(entries)
	if string(a) != string(b) {
		t.Fatal("GenerateGo is not deterministic")
	}
	if !strings.Contains(string(a), "DO NOT EDIT") {
		t.Fatal("generated source missing DO NOT EDIT marker")
	}
}

func TestVerify_DetectsMissingAndDriftedFiles(t *testing.T) {
	t.Parallel()
	entries, err := cataloggen.ParseV1([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	src, err := cataloggen.GenerateGo(entries)
	if err != nil {
		t.Fatal(err)
	}
	if err := cataloggen.VerifySource(doc, src, "catalog_gen.go"); err != nil {
		t.Fatalf("VerifySource on matching source: %v", err)
	}
	if err := cataloggen.VerifySource(doc, []byte("stale"), "catalog_gen.go"); err == nil {
		t.Fatal("VerifySource did not detect drift")
	}
	if err := cataloggen.VerifySource(doc, nil, "catalog_gen.go"); err == nil {
		t.Fatal("VerifySource did not report a missing file")
	}
}

func TestGenerateJSON_StableAndRoundTrips(t *testing.T) {
	t.Parallel()
	entries, err := cataloggen.ParseV1([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	a, err := cataloggen.GenerateJSON(entries)
	if err != nil {
		t.Fatalf("GenerateJSON: %v", err)
	}
	b, _ := cataloggen.GenerateJSON(entries)
	if string(a) != string(b) {
		t.Fatal("GenerateJSON is not deterministic")
	}
	// Round-trips as a JSON array of the catalog entries (camelCase keys for TS).
	var got []map[string]any
	if err := json.Unmarshal(a, &got); err != nil {
		t.Fatalf("output is not valid JSON: %v\n%s", err, a)
	}
	if len(got) != 3 {
		t.Fatalf("got %d entries, want 3", len(got))
	}
	first := got[0]
	for _, key := range []string{"code", "status", "type", "description", "action", "retryable"} {
		if _, ok := first[key]; !ok {
			t.Errorf("entry missing %q: %v", key, first)
		}
	}
	if got[1]["code"] != "quota_exceeded" || got[1]["retryable"] != false {
		t.Errorf("quota_exceeded entry = %v", got[1])
	}
	if _, err := cataloggen.GenerateJSON(nil); err == nil {
		t.Fatal("GenerateJSON(nil) returned nil error")
	}
}

func TestVerifyJSON_DetectsDrift(t *testing.T) {
	t.Parallel()
	entries, err := cataloggen.ParseV1([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	src, err := cataloggen.GenerateJSON(entries)
	if err != nil {
		t.Fatal(err)
	}
	if err := cataloggen.VerifyJSONSource(doc, src, "error-catalog.json"); err != nil {
		t.Fatalf("VerifyJSONSource on matching source: %v", err)
	}
	if err := cataloggen.VerifyJSONSource(doc, []byte("[]"), "error-catalog.json"); err == nil {
		t.Fatal("VerifyJSONSource did not detect drift")
	}
	if err := cataloggen.VerifyJSONSource(doc, nil, "error-catalog.json"); err == nil {
		t.Fatal("VerifyJSONSource did not report missing file")
	}
}
