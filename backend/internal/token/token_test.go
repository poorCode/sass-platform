package token_test

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/token"
)

var apiKeyRe = regexp.MustCompile(`^sk-[0-9A-Za-z]{43}$`)
var base62Re = regexp.MustCompile(`^[0-9A-Za-z]{43}$`)

func TestGenerateAPIKey_FormatHashAndLast4(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		key, hash, last4 := token.GenerateAPIKey()
		if !apiKeyRe.MatchString(key) {
			t.Fatalf("key = %q, want sk- + 43 base62 chars", key)
		}
		if seen[key] {
			t.Fatalf("duplicate API key generated: %q", key)
		}
		seen[key] = true

		sum := sha256.Sum256([]byte(key))
		if want := hex.EncodeToString(sum[:]); hash != want {
			t.Fatalf("hash = %q, want SHA-256 hex %q", hash, want)
		}
		if len(hash) != 64 {
			t.Fatalf("hash length = %d, want 64", len(hash))
		}
		if last4 != key[len(key)-4:] {
			t.Fatalf("last4 = %q, want %q", last4, key[len(key)-4:])
		}
		// The hash must not contain the plaintext key.
		if strings.Contains(hash, key) {
			t.Fatal("hash contains the plaintext key")
		}
	}
}

func TestHashSecret_IsSHA256Hex(t *testing.T) {
	t.Parallel()
	got := token.HashSecret("hello")
	sum := sha256.Sum256([]byte("hello"))
	if got != hex.EncodeToString(sum[:]) {
		t.Fatalf("HashSecret = %q", got)
	}
	if token.HashSecret("a") == token.HashSecret("b") {
		t.Fatal("HashSecret collision on distinct inputs")
	}
}

func TestParseAPIKey_ValidatesFormat(t *testing.T) {
	t.Parallel()
	key, _, _ := token.GenerateAPIKey()
	if !token.IsValidAPIKeyFormat(key) {
		t.Fatalf("generated key %q rejected by IsValidAPIKeyFormat", key)
	}
	invalid := []string{
		"",
		"sk-",
		"sk-short",
		"sk-" + strings.Repeat("!", 43),
		"sk-" + strings.Repeat("A", 42),
		"sk-" + strings.Repeat("A", 44),
		"sk_" + strings.Repeat("A", 43),
		"Bearer sk-" + strings.Repeat("A", 43),
		"sk-" + strings.Repeat("A", 43) + "\n",
	}
	for _, k := range invalid {
		if token.IsValidAPIKeyFormat(k) {
			t.Errorf("IsValidAPIKeyFormat(%q) = true, want false", k)
		}
	}
}

func TestGenerateOpaqueToken_Is256BitAndHashed(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{}
	for i := 0; i < 100; i++ {
		plaintext, hash := token.GenerateOpaqueToken()
		if len(plaintext) < 43 {
			t.Fatalf("opaque token %q shorter than 256-bit base64url (43 chars)", plaintext)
		}
		if strings.ContainsAny(plaintext, "+/=") {
			t.Fatalf("opaque token %q is not raw base64url", plaintext)
		}
		if seen[plaintext] {
			t.Fatalf("duplicate opaque token %q", plaintext)
		}
		seen[plaintext] = true
		if want := token.HashSecret(plaintext); hash != want {
			t.Fatalf("hash = %q, want HashSecret(plaintext) = %q", hash, want)
		}
	}
}

func TestGenerateInviteToken_MatchesFormat(t *testing.T) {
	t.Parallel()
	plaintext, hash := token.GenerateInviteToken()
	if len(plaintext) < 32 {
		t.Fatalf("invite token %q too short", plaintext)
	}
	if hash != token.HashSecret(plaintext) {
		t.Fatalf("invite hash mismatch")
	}
}
