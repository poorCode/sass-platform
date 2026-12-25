package estimator_test

import (
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/estimator"
)

// fakeTokenizer counts whitespace-separated words, a known-good stand-in for
// a model-family tokenizer in tests.
type fakeTokenizer struct{}

func (fakeTokenizer) Count(text string) int {
	n := 0
	inWord := false
	for _, r := range text {
		if r == ' ' || r == '\n' || r == '\t' {
			inWord = false
			continue
		}
		if !inWord {
			n++
			inWord = true
		}
	}
	return n
}

func TestEstimate_FallbackIsCeilBytesOver4(t *testing.T) {
	t.Parallel()
	est := estimator.New()
	cases := []struct {
		text string
		want int
	}{
		{"", 0},
		{"a", 1},           // ceil(1/4)
		{"abcd", 1},        // 4/4
		{"abcde", 2},       // ceil(5/4)
		{"hello world", 3}, // 11 bytes -> ceil(11/4)=3
	}
	for _, tc := range cases {
		got := est.EstimateInput("unknown-model", []byte(tc.text))
		if got.Tokens != tc.want {
			t.Errorf("EstimateInput(%q).Tokens = %d, want %d", tc.text, got.Tokens, tc.want)
		}
		if !got.Estimated {
			t.Errorf("EstimateInput(%q).Estimated = false, want true (fallback)", tc.text)
		}
		if got.Note == "" {
			t.Errorf("EstimateInput(%q).Note empty, want a usage note", tc.text)
		}
	}
}

func TestEstimate_RegisteredTokenizerIsUsed(t *testing.T) {
	t.Parallel()
	est := estimator.New()
	est.Register("gpt-", fakeTokenizer{})

	got := est.EstimateInput("gpt-x", []byte("one two three"))
	if got.Tokens != 3 {
		t.Fatalf("Tokens = %d, want 3 from fake tokenizer", got.Tokens)
	}
	if got.Tokenizer != "gpt-" {
		t.Fatalf("Tokenizer = %q, want gpt-", got.Tokenizer)
	}

	// An unregistered model still uses the byte fallback.
	got = est.EstimateInput("claude-x", []byte("one two three"))
	if got.Tokens != 3 { // 13 bytes / 4 -> 4? "one two three" = 13 bytes -> ceil(13/4)=4
		if got.Tokens != 4 {
			t.Fatalf("fallback tokens = %d, want 4", got.Tokens)
		}
	}
	if got.Tokenizer != estimator.FallbackTokenizer {
		t.Fatalf("Tokenizer = %q, want %q", got.Tokenizer, estimator.FallbackTokenizer)
	}
}

func TestEstimateOutput_EmptyAndText(t *testing.T) {
	t.Parallel()
	est := estimator.New()
	if got := est.EstimateOutput("unknown", nil); got.Tokens != 0 || !got.Estimated {
		t.Fatalf("EstimateOutput(nil) = %+v, want 0 tokens estimated", got)
	}
	got := est.EstimateOutput("unknown", []byte("hello world"))
	if got.Tokens != 3 || !got.Estimated {
		t.Fatalf("EstimateOutput = %+v, want 3 estimated", got)
	}
	est.Register("gpt-", fakeTokenizer{})
	got = est.EstimateOutput("gpt-x", []byte("a b c d"))
	if got.Tokens != 4 || got.Tokenizer != "gpt-" {
		t.Fatalf("EstimateOutput registered = %+v", got)
	}
}

func TestEstimateUsage_TotalAndCache(t *testing.T) {
	t.Parallel()
	est := estimator.New()
	u := est.EstimateUsage("unknown", []byte("hello world"), []byte("hi"))
	if u.InputTokens != 3 || u.OutputTokens != 1 {
		t.Fatalf("usage = %+v, want input=3 output=1", u)
	}
	if u.TotalTokens != 4 {
		t.Fatalf("TotalTokens = %d, want 4", u.TotalTokens)
	}
	if !u.Estimated {
		t.Fatal("Estimated = false, want true")
	}
	if u.CacheReadTokens != 0 {
		t.Fatalf("CacheReadTokens = %d, want 0", u.CacheReadTokens)
	}
}

func TestEstimate_RegisteredTokenizerBeatsFallbackPrefixes(t *testing.T) {
	t.Parallel()
	est := estimator.New()
	est.Register("claude-", fakeTokenizer{})
	est.Register("gpt-", fakeTokenizer{})

	if got := est.EstimateInput("claude-x", []byte("a b")); got.Tokenizer != "claude-" || got.Tokens != 2 {
		t.Fatalf("claude prefix lookup = %+v", got)
	}
	if got := est.EstimateInput("other", []byte("abcd")); got.Tokenizer != estimator.FallbackTokenizer || got.Tokens != 1 {
		t.Fatalf("fallback = %+v", got)
	}
}

func TestEstimate_ReserveFormula(t *testing.T) {
	t.Parallel()
	// reserved = input estimate + min(max_completion_tokens, model default output limit)
	// (docs/data/quota-and-rate-limit.md §3)
	if got := estimator.Reserve(100, 500, 4096); got != 600 {
		t.Fatalf("Reserve(100,500,4096) = %d, want 600", got)
	}
	if got := estimator.Reserve(100, 10000, 4096); got != 4196 {
		t.Fatalf("Reserve(100,10000,4096) = %d, want 4196", got)
	}
	if got := estimator.Reserve(100, 0, 4096); got != 4196 {
		t.Fatalf("Reserve(100,0,4096) = %d, want 4196 (unspecified max uses model default)", got)
	}
	if got := estimator.Reserve(100, -5, 4096); got != 4196 {
		t.Fatalf("Reserve negative max = %d", got)
	}
}

func TestUsageNoteConstants(t *testing.T) {
	t.Parallel()
	if estimator.NoteUsageMissingInterrupted != "usage_missing_interrupted" {
		t.Fatalf("NoteUsageMissingInterrupted = %q", estimator.NoteUsageMissingInterrupted)
	}
	if estimator.NotePreflightRejected != "preflight_rejected" {
		t.Fatalf("NotePreflightRejected = %q", estimator.NotePreflightRejected)
	}
	if estimator.FallbackTokenizer != "bytes_over_4" {
		t.Fatalf("FallbackTokenizer = %q", estimator.FallbackTokenizer)
	}
}

func TestWordTokenizer_CountsRunsPunctuationAndCJK(t *testing.T) {
	t.Parallel()
	tok := estimator.WordTokenizer{}
	cases := []struct {
		in   string
		want int
	}{
		{"", 0},
		{"hello", 1},
		{"hello world", 2},
		{"hello, world!", 4}, // two words + two punctuation runes
		{"hello_world", 1},   // underscore joins word chars
		{"a1 b2", 2},
		{"你好世界", 4}, // each non-ASCII letter is a token
		{"こんにちは", 5},
		{"hi 你好", 3},
		{"  \n\t ", 0},
	}
	for _, tc := range cases {
		if got := tok.Count(tc.in); got != tc.want {
			t.Errorf("WordTokenizer.Count(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestRegister_NilRemovesAndEmptyInput(t *testing.T) {
	t.Parallel()
	est := estimator.New()
	est.Register("gpt-", fakeTokenizer{})
	if got := est.EstimateInput("gpt-x", []byte("a b")); got.Tokenizer != "gpt-" {
		t.Fatalf("registered tokenizer not used: %+v", got)
	}
	est.Register("gpt-", nil)
	if got := est.EstimateInput("gpt-x", []byte("a b")); got.Tokenizer != estimator.FallbackTokenizer {
		t.Fatalf("nil Register did not remove tokenizer: %+v", got)
	}
	// Empty input with a registered tokenizer yields 0 tokens.
	est.Register("gpt-", fakeTokenizer{})
	got := est.EstimateInput("gpt-x", nil)
	if got.Tokens != 0 || got.Tokenizer != "gpt-" {
		t.Fatalf("empty input = %+v", got)
	}
}

func TestReserve_ZeroAndNegativeInputEstimate(t *testing.T) {
	t.Parallel()
	if got := estimator.Reserve(-10, 0, 100); got != 100 {
		t.Fatalf("Reserve(-10,0,100) = %d, want 100", got)
	}
	if got := estimator.Reserve(0, 0, 0); got != 0 {
		t.Fatalf("Reserve(0,0,0) = %d, want 0", got)
	}
}

func TestEstimateOutput_EmptyRegisteredTokenizer(t *testing.T) {
	t.Parallel()
	est := estimator.New()
	est.Register("gpt-", fakeTokenizer{})
	got := est.EstimateOutput("gpt-x", nil)
	if got.Tokens != 0 || got.Tokenizer != "gpt-" || !got.Estimated {
		t.Fatalf("EstimateOutput empty registered = %+v", got)
	}
}

func TestNew_UsesLocalTiktokenForOpenAIFamilies(t *testing.T) {
	t.Parallel()
	est := estimator.New()

	// A local BPE tokenizer (embedded tiktoken vocabulary) is used for a
	// known OpenAI family: "hello world" is 2 tokens in cl100k/o200k, not
	// ceil(11/4)=3 from the fallback.
	got := est.EstimateInput("gpt-4o-mini", []byte("hello world"))
	if got.Tokenizer == estimator.FallbackTokenizer {
		t.Fatalf("gpt-4o-mini used the bytes/4 fallback: %+v", got)
	}
	if got.Tokens != 2 {
		t.Fatalf("gpt-4o-mini EstimateInput(\"hello world\") = %d tokens, want 2 (cl100k/o200k)", got.Tokens)
	}
	if !got.Estimated || got.Note == "" {
		t.Fatalf("result not marked estimated: %+v", got)
	}

	// An unknown family falls back to ceil(bytes/4).
	got = est.EstimateInput("claude-x", []byte("hello world"))
	if got.Tokenizer != estimator.FallbackTokenizer || got.Tokens != 3 {
		t.Fatalf("claude-x = %+v, want bytes/4 fallback with 3 tokens", got)
	}
}

func TestNew_LazyTiktokenLoadsOnFirstUse(t *testing.T) {
	t.Parallel()
	est := estimator.New()
	got := est.EstimateInput("gpt-3.5-turbo", []byte("The quick brown fox jumps over the lazy dog."))
	if got.Tokenizer == estimator.FallbackTokenizer {
		t.Fatalf("gpt-3.5-turbo used the fallback: %+v", got)
	}
	if got.Tokens < 5 || got.Tokens > 15 {
		t.Fatalf("gpt-3.5-turbo token count = %d, expected roughly 9-11", got.Tokens)
	}
}
