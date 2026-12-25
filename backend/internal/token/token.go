// Package token generates and hashes the platform's credentials
// (docs/architecture/console-identity.md §2-§3, GLOSSARY.md API Key).
//
// API keys are `sk-` + 43 base62 characters (32 bytes of CSPRNG entropy,
// ~256 bits), opaque and self-describing only through the `sk-` prefix. Only
// the SHA-256 hash and the last 4 characters are stored; the plaintext is
// returned once on create/rotate (T-AUTH-01).
//
// Invitations, password resets and console sessions use 256-bit random opaque
// tokens of which only the SHA-256 hash is stored.
package token

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"math/big"
)

const (
	// apiKeyPrefix is the public API key prefix.
	apiKeyPrefix = "sk-"
	// apiKeyBodyLen is the number of base62 characters after the prefix.
	apiKeyBodyLen = 43
	// base62Alphabet is the 62-character alphabet for key bodies.
	base62Alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	// opaqueTokenBytes is the entropy of an opaque session/invite/reset token.
	opaqueTokenBytes = 32
)

var base62Max = big.NewInt(int64(len(base62Alphabet)))

// HashSecret returns the lowercase hex SHA-256 of s. It is the storage form
// for API keys, invitation/reset tokens and session tokens.
func HashSecret(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// GenerateAPIKey returns a fresh API key plaintext (`sk-` + 43 base62), its
// SHA-256 hash and the last 4 characters for display. The plaintext is shown
// to the caller once and never stored.
func GenerateAPIKey() (key, hash, last4 string) {
	body := randomBase62(apiKeyBodyLen)
	key = apiKeyPrefix + body
	return key, HashSecret(key), key[len(key)-4:]
}

// IsValidAPIKeyFormat reports whether s is `sk-` followed by exactly 43 base62
// characters.
func IsValidAPIKeyFormat(s string) bool {
	if len(s) != len(apiKeyPrefix)+apiKeyBodyLen {
		return false
	}
	if s[:len(apiKeyPrefix)] != apiKeyPrefix {
		return false
	}
	for i := len(apiKeyPrefix); i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')) {
			return false
		}
	}
	return true
}

// GenerateOpaqueToken returns a 256-bit random token (raw base64url, 43
// characters) and its SHA-256 hash. Used for console/ops session tokens,
// invitation tokens and password reset tokens.
func GenerateOpaqueToken() (plaintext, hash string) {
	b := make([]byte, opaqueTokenBytes)
	if _, err := rand.Read(b); err != nil {
		panic("token: crypto/rand failed: " + err.Error())
	}
	plaintext = base64.RawURLEncoding.EncodeToString(b)
	return plaintext, HashSecret(plaintext)
}

// GenerateInviteToken returns a one-time invitation token and its hash. The
// token is a 256-bit raw base64url string (URL-safe for /invite/[token]).
func GenerateInviteToken() (plaintext, hash string) {
	return GenerateOpaqueToken()
}

// randomBase62 returns n random characters drawn uniformly from the base62
// alphabet (rejection sampling over crypto/rand).
func randomBase62(n int) string {
	out := make([]byte, n)
	buf := make([]byte, 64)
	for i := 0; i < n; i++ {
		// Draw one big-endian uint16 below 62 via unbiased rejection.
		for {
			if _, err := rand.Read(buf[:2]); err != nil {
				panic("token: crypto/rand failed: " + err.Error())
			}
			v := int(buf[0])<<8 | int(buf[1])
			if v < 65536-(65536%len(base62Alphabet)) {
				out[i] = base62Alphabet[v%len(base62Alphabet)]
				break
			}
		}
	}
	return string(out)
}
