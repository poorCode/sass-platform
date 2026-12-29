package apikey_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/apikey"
	"github.com/poorCode/sass-platform/backend/internal/token"
)

var (
	keyRe  = regexp.MustCompile(`^sk-[0-9A-Za-z]{43}$`)
	hashRe = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// T-AUTH-01: API Key format is `sk-` + 43 base62 chars from crypto/rand, only
// the SHA-256 hex hash + last4 are derived for storage, and the plaintext is
// never recoverable from them.
func TestGenerate_FormatHashLast4(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{}
	for i := 0; i < 300; i++ {
		key, hash, last4 := apikey.Generate()
		if !keyRe.MatchString(key) {
			t.Fatalf("key = %q, want sk- + 43 base62 chars", key)
		}
		if seen[key] {
			t.Fatalf("duplicate key generated: %q", key)
		}
		seen[key] = true
		sum := sha256.Sum256([]byte(key))
		if want := hex.EncodeToString(sum[:]); hash != want {
			t.Fatalf("hash = %q, want SHA-256 hex %q", hash, want)
		}
		if !hashRe.MatchString(hash) {
			t.Fatalf("hash = %q, want 64 lowercase hex chars", hash)
		}
		if last4 != key[len(key)-4:] || len(last4) != 4 {
			t.Fatalf("last4 = %q, want last 4 chars of key %q", last4, key)
		}
		if strings.Contains(hash, key) || strings.Contains(last4, key) {
			t.Fatal("derived metadata contains the plaintext key")
		}
		if got := apikey.Hash(key); got != hash {
			t.Fatalf("Hash(key) = %q, want %q", got, hash)
		}
		if got := apikey.Last4(key); got != last4 {
			t.Fatalf("Last4(key) = %q, want %q", got, last4)
		}
	}
}

func TestIsValid_FormatCheck(t *testing.T) {
	t.Parallel()
	key, _, _ := apikey.Generate()
	if !apikey.IsValid(key) {
		t.Fatalf("generated key %q rejected", key)
	}
	invalid := []string{
		"", "sk-", "sk-short",
		"sk-" + strings.Repeat("!", 43),
		"sk-" + strings.Repeat("A", 42),
		"sk-" + strings.Repeat("A", 44),
		"pk-" + strings.Repeat("A", 43),
		"Bearer sk-" + strings.Repeat("A", 43),
		"sk-" + strings.Repeat("A", 42) + "\n",
		" sk-" + strings.Repeat("A", 43),
	}
	for _, k := range invalid {
		if apikey.IsValid(k) {
			t.Errorf("IsValid(%q) = true, want false", k)
		}
	}
}

func TestHash_MatchesTokenHashSecret(t *testing.T) {
	t.Parallel()
	key, _, _ := apikey.Generate()
	if apikey.Hash(key) != token.HashSecret(key) {
		t.Fatal("apikey.Hash disagrees with token.HashSecret")
	}
}

func TestAuthCacheKey_AndTTLs(t *testing.T) {
	t.Parallel()
	hash := apikey.Hash("sk-" + strings.Repeat("A", 43))
	if got, want := apikey.AuthCacheKey(hash), "apikey:auth:"+hash; got != want {
		t.Fatalf("AuthCacheKey = %q, want %q", got, want)
	}
	if apikey.AuthCachePositiveTTL != 60*time.Second {
		t.Errorf("positive TTL = %v, want 60s", apikey.AuthCachePositiveTTL)
	}
	if apikey.AuthCacheNegativeTTL != 5*time.Second {
		t.Errorf("negative TTL = %v, want 5s", apikey.AuthCacheNegativeTTL)
	}
}

func TestAuthCacheEntry_EncodeDecodeRoundTrip(t *testing.T) {
	t.Parallel()
	exp := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	entry := apikey.AuthCacheEntry{
		KeyID: "key_1", OrgID: "org_1", ProjectID: "prj_1",
		KeyStatus: "active", ProjectStatus: "active", OrgStatus: "active",
		ExpiresAt: &exp, Last4: "abcd",
	}
	raw := apikey.EncodeAuthCacheEntry(entry)
	var decoded apikey.AuthCacheEntry
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		t.Fatalf("encoded entry is not JSON: %v (%s)", err, raw)
	}
	if decoded.KeyID != "key_1" || decoded.KeyStatus != "active" || decoded.Last4 != "abcd" {
		t.Fatalf("decoded = %+v", decoded)
	}

	got, found, err := apikey.DecodeAuthCacheEntry(raw)
	if err != nil || !found || got.KeyID != "key_1" || got.ProjectID != "prj_1" ||
		got.ProjectStatus != "active" || got.OrgStatus != "active" || got.ExpiresAt == nil || !got.ExpiresAt.Equal(exp) {
		t.Fatalf("DecodeAuthCacheEntry = %+v found=%v err=%v", got, found, err)
	}

	// The negative-cache sentinel decodes as "cached not-found", distinct
	// from an empty string (cache miss).
	if _, found, err := apikey.DecodeAuthCacheEntry(apikey.AuthCacheNegativeValue); err != nil || found {
		t.Fatalf("negative value: found=%v err=%v, want found=false nil", found, err)
	}
	if apikey.AuthCacheNegativeValue == "" {
		t.Fatal("negative cache value must not be empty: empty means cache miss")
	}
	if _, _, err := apikey.DecodeAuthCacheEntry("{not json"); err == nil {
		t.Fatal("malformed cache entry must return an error")
	}
}
