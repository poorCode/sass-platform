// Package cataloggen parses the v1 error table from docs/api/v1-contract.md
// §5.2 and generates the Go error catalog consumed by internal/errorcatalog
// (T-OBS-04). It is separate from the generated package so the generator can
// run before the generated file exists.
package cataloggen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/format"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// Entry is one row of the v1 error code table.
type Entry struct {
	Code        string
	Status      int
	Type        string
	Description string
	Action      string
	Retryable   bool
}

var (
	backtickRe = regexp.MustCompile("`([^`]*)`")
	boldRe     = regexp.MustCompile(`\*\*([^*]*)\*\*`)
)

// stripMarkdown removes inline code ticks and bold markers from a table cell.
func stripMarkdown(s string) string {
	s = backtickRe.ReplaceAllString(s, "$1")
	s = boldRe.ReplaceAllString(s, "$1")
	return strings.TrimSpace(s)
}

// ParseV1 extracts the v1 error table (docs/api/v1-contract.md §5.2) from the
// contract markdown. It fails when the section or its rows are missing or
// malformed.
func ParseV1(doc []byte) ([]Entry, error) {
	text := string(doc)
	const heading = "### 5.2 平台错误码表"
	idx := strings.Index(text, heading)
	if idx < 0 {
		return nil, fmt.Errorf("errorcatalog: heading %q not found", heading)
	}
	section := text[idx+len(heading):]
	if next := strings.Index(section, "\n## "); next >= 0 {
		section = section[:next]
	} else if next := strings.Index(section, "\n### "); next >= 0 {
		section = section[:next]
	}

	var entries []Entry
	seen := map[string]bool{}
	for _, line := range strings.Split(section, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "|") {
			continue
		}
		cells := splitRow(line)
		if len(cells) != 4 {
			continue
		}
		// Skip the header row and the separator row.
		if cells[0] == "HTTP" || strings.HasPrefix(cells[0], "---") {
			continue
		}
		status, err := strconv.Atoi(strings.TrimSpace(cells[0]))
		if err != nil {
			return nil, fmt.Errorf("errorcatalog: bad status %q in row %q", cells[0], line)
		}
		typ := stripMarkdown(cells[1])
		code := stripMarkdown(cells[2])
		if code == "" || typ == "" {
			return nil, fmt.Errorf("errorcatalog: empty code/type in row %q", line)
		}
		if seen[code] {
			return nil, fmt.Errorf("errorcatalog: duplicate code %q", code)
		}
		seen[code] = true

		desc := stripMarkdown(cells[3])
		entries = append(entries, Entry{
			Code:        code,
			Status:      status,
			Type:        typ,
			Description: desc,
			Action:      deriveAction(desc, status, code),
			Retryable:   isRetryable(status, code),
		})
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("errorcatalog: no error rows found under %q", heading)
	}
	return entries, nil
}

// splitRow splits a markdown table row into trimmed cells.
func splitRow(line string) []string {
	line = strings.TrimPrefix(line, "|")
	line = strings.TrimSuffix(line, "|")
	parts := strings.Split(line, "|")
	out := make([]string, len(parts))
	for i, p := range parts {
		out[i] = strings.TrimSpace(p)
	}
	return out
}

// actionOverrides are curated developer actions for codes whose contract
// description does not end in an action clause (it is a consequence, a status
// or a note), or where observability.md §7.1 gives an explicit example
// (rate_limit_exceeded / quota_exceeded / api_key_revoked).
var actionOverrides = map[string]string{
	"missing_api_key":    "检查 Authorization 头，携带 `Bearer sk-...` 形式的 API Key 后重试",
	"invalid_api_key":    "检查 API Key 是否正确（未知 Key）；必要时在控制台创建新的 API Key",
	"api_key_revoked":    "在控制台创建新的 API Key",
	"project_archived":   "项目已归档不可调用；请管理员在控制台恢复项目（取消归档）后重试",
	"model_not_allowed":  "该模型不在平台/项目允许范围；联系平台确认可用模型",
	"model_not_found":    "确认模型名是否在 GET /v1/models 列表中；模型未启用时联系平台",
	"not_found":          "确认请求路径或资源 ID 后重试",
	"method_not_allowed": "该路径存在但方法不对；改用支持的 HTTP 方法",
	"conflict":           "并发修改冲突；重新获取最新状态后重试",
	"request_too_large":  "缩小请求体后重试",
	"quota_exceeded":     "本月额度用尽，重试无意义；联系平台调整或等下月 UTC 1 日重置",
}

// deriveAction returns the developer action: a curated override when present,
// otherwise the text after the last "；" in the description, otherwise a
// status-based default.
func deriveAction(desc string, status int, code string) string {
	if a, ok := actionOverrides[code]; ok {
		return a
	}
	if i := strings.LastIndex(desc, "；"); i >= 0 && i+len("；") < len(desc) {
		action := strings.TrimSpace(desc[i+len("；"):])
		if action != "" {
			return action
		}
	}
	switch {
	case status == 429:
		return "稍后重试或降低请求频率"
	case status >= 500:
		return "稍后重试；持续失败请联系平台支持"
	case status == 401:
		return "检查或重新获取 API Key 后重试"
	case status == 403:
		return "确认权限与项目/组织状态后重试"
	case status == 404:
		return "确认请求路径或资源 ID 后重试"
	default:
		return "修正请求后重试"
	}
}

// isRetryable applies the retry convention of docs/api/v1-contract.md §6:
// 4xx other than 408/409/429 are not retryable; quota_exceeded is explicitly
// not retryable; 429/408/409/5xx are retryable.
func isRetryable(status int, code string) bool {
	if code == "quota_exceeded" {
		return false
	}
	if status == 429 || status == 408 || status == 409 || status >= 500 {
		return true
	}
	return false
}

// GenerateGo renders the generated Go source for entries. Output is
// deterministic so Verify can compare byte-for-byte.
func GenerateGo(entries []Entry) ([]byte, error) {
	if len(entries) == 0 {
		return nil, fmt.Errorf("errorcatalog: no entries to generate")
	}
	var b bytes.Buffer
	b.WriteString("// Code generated by cmd/errorcatalog from docs/api/v1-contract.md §5.2. DO NOT EDIT.\n\n")
	b.WriteString("package errorcatalog\n\n")
	b.WriteString("// v1Entries is the v1 error catalog generated from docs/api/v1-contract.md §5.2.\n")
	b.WriteString("var v1Entries = []Entry{\n")
	for _, e := range entries {
		b.WriteString("\t{\n")
		fmt.Fprintf(&b, "\t\tCode: %q,\n", e.Code)
		fmt.Fprintf(&b, "\t\tStatus: %d,\n", e.Status)
		fmt.Fprintf(&b, "\t\tType: %q,\n", e.Type)
		fmt.Fprintf(&b, "\t\tDescription: %q,\n", e.Description)
		fmt.Fprintf(&b, "\t\tAction: %q,\n", e.Action)
		fmt.Fprintf(&b, "\t\tRetryable: %t,\n", e.Retryable)
		b.WriteString("\t},\n")
	}
	b.WriteString("}\n")
	formatted, err := format.Source(b.Bytes())
	if err != nil {
		return nil, fmt.Errorf("errorcatalog: gofmt generated source: %w", err)
	}
	return formatted, nil
}

// Verify checks that the generated file at path matches the contract doc.
func Verify(doc string, path string) error {
	got, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("errorcatalog: read %s: %w", path, err)
	}
	return VerifySource(doc, got, path)
}

// VerifySource compares checked-in source against the doc. A nil got (missing
// file) is an error.
func VerifySource(doc string, got []byte, path string) error {
	if got == nil {
		return fmt.Errorf("errorcatalog: read %s: file missing or unreadable", path)
	}
	entries, err := ParseV1([]byte(doc))
	if err != nil {
		return err
	}
	want, err := GenerateGo(entries)
	if err != nil {
		return err
	}
	if !bytes.Equal(got, want) {
		return fmt.Errorf("errorcatalog: %s is out of date with docs/api/v1-contract.md §5.2", path)
	}
	return nil
}

// GenerateJSON renders the error catalog as deterministic JSON for the web
// console (web/src/lib/error-catalog.json), consumed by the /docs error table
// and the call-record detail (T-OBS-04). Keys are camelCase to match the
// TypeScript consumer; entries stay in contract order.
func GenerateJSON(entries []Entry) ([]byte, error) {
	if len(entries) == 0 {
		return nil, fmt.Errorf("errorcatalog: no entries to generate")
	}
	out := make([]jsonEntry, 0, len(entries))
	for _, e := range entries {
		out = append(out, jsonEntry{
			Code:        e.Code,
			Status:      e.Status,
			Type:        e.Type,
			Description: e.Description,
			Action:      e.Action,
			Retryable:   e.Retryable,
		})
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(out); err != nil {
		return nil, fmt.Errorf("errorcatalog: encode JSON: %w", err)
	}
	return b.Bytes(), nil
}

type jsonEntry struct {
	Code        string `json:"code"`
	Status      int    `json:"status"`
	Type        string `json:"type"`
	Description string `json:"description"`
	Action      string `json:"action"`
	Retryable   bool   `json:"retryable"`
}

// VerifyJSONSource compares checked-in JSON source against the doc. A nil got
// (missing file) is an error.
func VerifyJSONSource(doc string, got []byte, path string) error {
	if got == nil {
		return fmt.Errorf("errorcatalog: read %s: file missing or unreadable", path)
	}
	entries, err := ParseV1([]byte(doc))
	if err != nil {
		return err
	}
	want, err := GenerateJSON(entries)
	if err != nil {
		return err
	}
	if !bytes.Equal(got, want) {
		return fmt.Errorf("errorcatalog: %s is out of date with docs/api/v1-contract.md §5.2", path)
	}
	return nil
}

// VerifyJSON checks that the JSON file at path matches the contract doc.
func VerifyJSON(doc, path string) error {
	got, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("errorcatalog: read %s: %w", path, err)
	}
	return VerifyJSONSource(doc, got, path)
}
