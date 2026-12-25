// Package contract exposes the byte-level golden fixtures under
// backend/testdata/golden to the Go test suites (ADR-0019: contract examples
// are golden fixtures in the Go unit suite, no separate contract framework).
//
// Fixture directories:
//
//	v1/       data-plane /v1 contract samples (SSE frames, error envelopes,
//	          429 headers, /v1/models, chat completion)
//	console/  /console/api samples (error envelopes, session, pagination,
//	          key create secret-once, invitation created, ...)
//	ops/      /ops/api samples (error envelopes, session, models, org, quota,
//	          user search, reset link)
//
// Behavioural contract tests in later tickets (IMP-05..08, IMP-10, IMP-15)
// load a fixture through Fixture and assert the handler output byte-for-byte
// (or structurally where fields are dynamic such as request_id/created_at).
package contract

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

// GoldenDir is the repository path (relative to backend/internal/contract)
// holding the golden fixtures.
const GoldenDir = "../../testdata/golden"

// Fixture is one golden file loaded from GoldenDir.
type Fixture struct {
	// Rel is the path relative to the golden root, e.g. "v1/sse_stream.txt".
	Rel string
	// Body is the raw file content.
	Body []byte
}

// Load returns the fixture at rel (relative to the golden root), e.g.
// "console/session.json".
func Load(rel string) (Fixture, error) {
	b, err := os.ReadFile(filepath.Join(GoldenDir, filepath.FromSlash(rel)))
	if err != nil {
		return Fixture{}, fmt.Errorf("golden fixture %s: %w", rel, err)
	}
	return Fixture{Rel: rel, Body: b}, nil
}

// MustLoad is Load that panics on error; for test setup.
func MustLoad(rel string) Fixture {
	f, err := Load(rel)
	if err != nil {
		panic(err)
	}
	return f
}

// LoadDir returns every regular file directly under sub (e.g. "v1"),
// sorted by relative path.
func LoadDir(sub string) ([]Fixture, error) {
	dir := filepath.Join(GoldenDir, filepath.FromSlash(sub))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("golden dir %s: %w", sub, err)
	}
	var out []Fixture
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, fmt.Errorf("golden fixture %s/%s: %w", sub, e.Name(), err)
		}
		out = append(out, Fixture{Rel: sub + "/" + e.Name(), Body: b})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Rel < out[j].Rel })
	return out, nil
}

// MustLoadDir is LoadDir that panics on error; for test setup.
func MustLoadDir(sub string) []Fixture {
	fs, err := LoadDir(sub)
	if err != nil {
		panic(err)
	}
	return fs
}

// Names returns the file names (without directory) of fixtures in a directory.
func Names(fs []Fixture) []string {
	out := make([]string, len(fs))
	for i, f := range fs {
		out[i] = filepath.Base(f.Rel)
	}
	return out
}
