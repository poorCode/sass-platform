package audit_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// T-AUD-15 (docs/operations/audit-and-privacy.md §9): the external
// data-handling notice (§6.1) appears in the access documentation / privacy
// notice (docs/operations/audit-and-privacy.md and the console /docs page),
// documents make no compliance-certification claims (§7), and the application
// logs carry no IP/UA fields or body/SSE frames/credentials (T-OBS-02
// regression).
//
// Paths are relative to backend/internal/audit (test working directory).
const (
	auditDocPath  = "../../../docs/operations/audit-and-privacy.md"
	opsDocsDir    = "../../../docs/operations"
	docsPagePath  = "../../../web/src/app/(app)/docs/page.tsx"
	obslogDir     = "../../internal/obslog"
	obslogTestSrc = "../../internal/obslog/obslog_test.go"
)

// noticeText is the §6.1 external notice (docs/operations/audit-and-privacy.md
// §6.1). It must appear verbatim (modulo whitespace/JSX markup) in both the
// doc and the /docs page.
const noticeText = "删除 Organization / Project 会移除组织与项目元数据（软删 30 天后硬删，API Key 立即失效）。UsageEvent、UsageAggregate、CallRecord 与审计事件作为计量与安全审计事实数据，按各自保留期继续保留（UsageEvent/UsageAggregate/审计 24 个月、CallRecord 90 天），不随租户删除而删除；它们不与活租户提供任何服务，仅用于对账与安全审计。"

// neutralBullets are the factual, non-certification data-handling statements of
// audit-and-privacy.md §7 that the /docs page must carry.
var neutralBullets = []string{
	"单一区域",
	"不收集请求/响应内容",
	"CallRecord 无 body/IP/UA",
	"token 与元数据",
	"不落金额",
	"不主动做跨境数据传输",
}

// forbiddenClaims are compliance-certification claims that must never be
// asserted (§7: v1 does not pursue any compliance certification). Any match in
// docs/operations/*.md is only tolerated on an explicit negation line.
var forbiddenClaims = []string{
	"ISO 27001",
	"ISO27001",
	"SOC 2",
	"SOC2",
	"等保",
	"GDPR",
	"认证通过",
	"已认证",
	"compliance certified",
	"is certified",
	"are certified",
}

func readRepoFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

// collapseWS trims and collapses all whitespace runs to a single space so the
// same notice can be matched across markdown blockquote and JSX text nodes.
func collapseWS(s string) string {
	fields := strings.Fields(s)
	return strings.Join(fields, " ")
}

// jsxVisibleText strips JSX comments and tags from page.tsx, keeping the text
// between them; whitespace collapsing then mirrors how React renders text
// nodes (a tag boundary acts like a space).
func jsxVisibleText(src string) string {
	commentRE := regexp.MustCompile(`(?s)\{/\*.*?\*/\}`)
	tagRE := regexp.MustCompile(`(?s)<[^>]+>`)
	s := commentRE.ReplaceAllString(src, " ")
	s = tagRE.ReplaceAllString(s, " ")
	// Strip template string artefacts JSX may leave behind (braces are text
	// separators, not content).
	s = strings.NewReplacer("{", " ", "}", " ", "\"", " ").Replace(s)
	return collapseWS(s)
}

// stripMarkdownBlockquote removes the leading "> " markers of the §6.1 quote
// so the raw notice text can be compared directly.
func stripMarkdownBlockquote(src string) string {
	var out []string
	for _, line := range strings.Split(src, "\n") {
		out = append(out, strings.TrimPrefix(strings.TrimPrefix(line, "> "), ">"))
	}
	return collapseWS(strings.ReplaceAll(strings.Join(out, "\n"), "**", ""))
}

func TestTAUD15_NoticeTextInDocAndDocsPage(t *testing.T) {
	doc := stripMarkdownBlockquote(readRepoFile(t, auditDocPath))
	page := jsxVisibleText(readRepoFile(t, docsPagePath))
	want := collapseWS(noticeText)

	if !strings.Contains(doc, want) {
		t.Errorf("docs/operations/audit-and-privacy.md §6.1 notice text not found verbatim")
	}
	if !strings.Contains(page, want) {
		t.Errorf("web/src/app/(app)/docs/page.tsx does not carry the §6.1 notice text verbatim")
	}

	// Neutral §7 bullets on the /docs page and in the doc. Bullet fragments
	// may be split across JSX tags, so match against the collapsed text with
	// spaces removed at tag boundaries as well as the plain collapsed text.
	pageNoSpace := strings.ReplaceAll(page, " ", "")
	for _, bullet := range neutralBullets {
		if !strings.Contains(page, bullet) && !strings.Contains(pageNoSpace, strings.ReplaceAll(bullet, " ", "")) {
			t.Errorf("/docs page missing neutral data-handling statement %q", bullet)
		}
	}
	docBullets := []string{
		"数据存储单一区域",
		"不收集请求/响应内容（日志不记 body/SSE 帧；CallRecord 无 body/IP/UA）",
		"计量事件只存 token 与元数据、不落金额",
		"不主动做跨境数据传输",
	}
	for _, bullet := range docBullets {
		if !strings.Contains(doc, bullet) {
			t.Errorf("audit-and-privacy.md §7 missing neutral statement %q", bullet)
		}
	}
}

func TestTAUD15_NoComplianceCertificationClaims(t *testing.T) {
	// The public /docs page must not mention certification schemes at all.
	page := readRepoFile(t, docsPagePath)
	for _, claim := range forbiddenClaims {
		if strings.Contains(page, claim) {
			t.Errorf("/docs page contains compliance-certification claim %q", claim)
		}
	}

	// docs/operations/*.md: claims are only allowed on an explicit "v1 不做任何
	// 合规认证" negation line (audit-and-privacy.md §7).
	files, err := filepath.Glob(filepath.Join(opsDocsDir, "*.md"))
	if err != nil {
		t.Fatalf("glob docs/operations: %v", err)
	}
	if len(files) == 0 {
		t.Fatalf("no docs/operations/*.md found")
	}
	for _, file := range files {
		src := readRepoFile(t, file)
		for i, line := range strings.Split(src, "\n") {
			for _, claim := range forbiddenClaims {
				if !strings.Contains(line, claim) {
					continue
				}
				if strings.Contains(line, "不做任何合规认证") {
					continue // §7 negation, not a claim
				}
				t.Errorf("%s:%d mentions %q outside the \"不做任何合规认证\" negation: %s",
					filepath.Base(file), i+1, claim, strings.TrimSpace(line))
			}
		}
	}
}

func TestTAUD15_ObslogNoIPOrUserAgentAndTOBS02Regression(t *testing.T) {
	// T-OBS-02 regression: the log-field tests exist and keep the unified field
	// set plus secret scrubbing.
	testSrc := readRepoFile(t, obslogTestSrc)
	for _, want := range []string{
		"func TestMiddleware_OneSummaryInfoLogWithUnifiedFields(",
		"func TestFieldsAndEmitSummary_ScrubsSensitiveValues(",
		"redact.Placeholder",
	} {
		if !strings.Contains(testSrc, want) {
			t.Errorf("T-OBS-02 regression test marker %q missing from internal/obslog/obslog_test.go", want)
		}
	}

	// No IP / User-Agent log fields in obslog non-test sources: neither as
	// struct/map literal keys nor as field constants/labels.
	fieldKeyRE := regexp.MustCompile(`"(?:ip|client_ip|user_agent|user-agent|remote_addr)"\s*[:=,}]|=\s*"(?:ip|client_ip|user_agent|user-agent|remote_addr)"`)
	entries, err := os.ReadDir(obslogDir)
	if err != nil {
		t.Fatalf("read internal/obslog: %v", err)
	}
	checked := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		checked++
		src := readRepoFile(t, filepath.Join(obslogDir, name))
		if loc := fieldKeyRE.FindString(src); loc != "" {
			t.Errorf("internal/obslog/%s emits an IP/UA log field: %q", name, loc)
		}
	}
	if checked == 0 {
		t.Fatalf("no obslog non-test Go sources found")
	}
}
