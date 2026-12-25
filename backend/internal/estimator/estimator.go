// Package estimator estimates token counts locally when upstream usage is
// missing (docs/data/metering-model.md §3): a per-model-family local tokenizer
// when registered, otherwise the byte fallback ceil(bytes/4). It never calls an
// upstream tokenizer endpoint.
//
// Results carry estimated=true and a usage_note reason (e.g.
// usage_missing_interrupted) so UsageEvent/CallRecord record why the value is
// an estimate.
package estimator

import (
	"strings"
	"sync"
	"unicode"

	"github.com/tiktoken-go/tokenizer"
)

// Usage note constants stored on CallRecord.usage_note / UsageEvent.
const (
	// NoteUsageMissingInterrupted: upstream returned no usage on an
	// interrupted/abnormal path, so tokens were estimated.
	NoteUsageMissingInterrupted = "usage_missing_interrupted"
	// NotePreflightRejected: the request was rejected before reaching the
	// upstream, so it is not metered.
	NotePreflightRejected = "preflight_rejected"
	// FallbackTokenizer names the bytes/4 estimator in result metadata.
	FallbackTokenizer = "bytes_over_4"
)

// Tokenizer counts tokens in text using a model-family local tokenizer.
type Tokenizer interface {
	Count(text string) int
}

// Input is the result of estimating one side (input or output) of a request.
type Input struct {
	Tokens    int
	Estimated bool
	Note      string
	Tokenizer string
}

// Usage is the full estimated usage for a request.
type Usage struct {
	InputTokens     int
	OutputTokens    int
	CacheReadTokens int
	TotalTokens     int
	Estimated       bool
	UsageNote       string
}

// Estimator holds the registered model-family tokenizers.
type Estimator struct {
	mu         sync.RWMutex
	tokenizers map[string]Tokenizer // prefix -> tokenizer
}

// New returns an Estimator with the built-in local tokenizers registered for
// model families whose tokenizer is available offline (the embedded OpenAI
// tiktoken BPE vocabularies: o200k_base and cl100k_base). Models of other
// families (e.g. claude-*) have no local tokenizer and use the documented
// bytes/4 fallback (docs/data/metering-model.md §3). Register more families
// via Register.
func New() *Estimator {
	e := &Estimator{tokenizers: map[string]Tokenizer{}}
	for _, prefix := range []string{"o1-", "o3-", "o4-", "chatgpt-4o-", "gpt-4o"} {
		e.tokenizers[prefix] = &lazyTiktoken{encoding: tokenizer.O200kBase}
	}
	for _, prefix := range []string{"gpt-4-", "gpt-4", "gpt-3.5-", "gpt-35-turbo-", "text-embedding-", "text-davinci-", "code-davinci-"} {
		e.tokenizers[prefix] = &lazyTiktoken{encoding: tokenizer.Cl100kBase}
	}
	return e
}

// Register installs a tokenizer for the given model-name prefix (matched
// longest-first). Passing nil removes the registration.
func (e *Estimator) Register(prefix string, t Tokenizer) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if t == nil {
		delete(e.tokenizers, prefix)
		return
	}
	e.tokenizers[prefix] = t
}

// lookup finds the tokenizer for model by longest matching prefix.
func (e *Estimator) lookup(model string) (string, Tokenizer, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	best := ""
	var bestT Tokenizer
	for prefix, t := range e.tokenizers {
		if strings.HasPrefix(model, prefix) && len(prefix) > len(best) {
			best, bestT = prefix, t
		}
	}
	if bestT == nil {
		return "", nil, false
	}
	return best, bestT, true
}

// EstimateInput estimates the input token count for model from raw input
// bytes. With a registered family tokenizer it counts locally; otherwise it
// falls back to ceil(bytes/4). Results are always marked Estimated.
func (e *Estimator) EstimateInput(model string, input []byte) Input {
	if prefix, tok, ok := e.lookup(model); ok {
		return Input{
			Tokens:    tok.Count(string(input)),
			Estimated: true,
			Note:      NoteUsageMissingInterrupted,
			Tokenizer: prefix,
		}
	}
	return Input{
		Tokens:    bytesOver4(input),
		Estimated: true,
		Note:      NoteUsageMissingInterrupted,
		Tokenizer: FallbackTokenizer,
	}
}

// EstimateOutput estimates the output token count for model from the content
// bytes received so far (streamed deltas or the assembled message).
func (e *Estimator) EstimateOutput(model string, output []byte) Input {
	if len(output) == 0 {
		return Input{Tokens: 0, Estimated: true, Note: NoteUsageMissingInterrupted, Tokenizer: tokenizerName(e, model)}
	}
	return e.EstimateInput(model, output)
}

// EstimateUsage returns the full estimated usage (input + output, total =
// input + output; cache read is 0 unless the upstream supplied it).
func (e *Estimator) EstimateUsage(model string, input, output []byte) Usage {
	in := e.EstimateInput(model, input)
	out := e.EstimateOutput(model, output)
	return Usage{
		InputTokens:  in.Tokens,
		OutputTokens: out.Tokens,
		TotalTokens:  in.Tokens + out.Tokens,
		Estimated:    true,
		UsageNote:    NoteUsageMissingInterrupted,
	}
}

func tokenizerName(e *Estimator, model string) string {
	if prefix, _, ok := e.lookup(model); ok {
		return prefix
	}
	return FallbackTokenizer
}

// bytesOver4 is the documented fallback: ceil(len(b) / 4).
func bytesOver4(b []byte) int {
	if len(b) == 0 {
		return 0
	}
	return (len(b) + 3) / 4
}

// Reserve implements the reservation formula
// (docs/data/quota-and-rate-limit.md §3):
//
//	reserved = inputEstimate + min(maxCompletionTokens, modelDefaultOutputLimit)
//
// where maxCompletionTokens <= 0 (unspecified) uses the model default.
func Reserve(inputEstimate, maxCompletionTokens, modelDefaultOutputLimit int) int {
	completion := maxCompletionTokens
	if completion <= 0 {
		completion = modelDefaultOutputLimit
	}
	if completion > modelDefaultOutputLimit {
		completion = modelDefaultOutputLimit
	}
	if completion < 0 {
		completion = 0
	}
	if inputEstimate < 0 {
		inputEstimate = 0
	}
	return inputEstimate + completion
}

// lazyTiktoken wraps a tiktoken BPE codec, loading the embedded vocabulary on
// first use (the vocabularies are large; models that use the fallback should
// not pay for loading them). Codec.Count is safe for concurrent use.
type lazyTiktoken struct {
	encoding tokenizer.Encoding
	once     sync.Once
	codec    tokenizer.Codec
	initErr  error
}

// Count implements Tokenizer. It returns 0 when the codec cannot be loaded
// (the caller falls back to bytes/4 only if the model is not matched; a loaded
// encoding is compiled into the binary so init errors are not expected).
func (t *lazyTiktoken) Count(text string) int {
	t.once.Do(func() {
		t.codec, t.initErr = tokenizer.Get(t.encoding)
	})
	if t.initErr != nil || t.codec == nil {
		return 0
	}
	n, err := t.codec.Count(text)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// WordTokenizer is a dependency-free local approximation: each run of ASCII
// letters/digits/underscore is one token, each non-ASCII letter (e.g. a CJK
// character) is one token, and each ASCII punctuation rune is one token.
// Services may Register it for a model-family prefix when no vendor
// vocabulary is available.
type WordTokenizer struct{}

// Count implements Tokenizer.
func (WordTokenizer) Count(text string) int {
	if text == "" {
		return 0
	}
	tokens := 0
	var prev rune
	in := false
	for _, r := range text {
		switch {
		case unicode.IsSpace(r):
			in = false
		case r > 127 && !unicode.IsSpace(r) && unicode.IsLetter(r):
			// CJK / non-ASCII letters: one token per rune.
			tokens++
			in = false
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_':
			if !in {
				tokens++
			}
			in = true
			prev = r
			_ = prev
		default:
			// ASCII punctuation: one token per punctuation rune.
			tokens++
			in = false
		}
	}
	return tokens
}
