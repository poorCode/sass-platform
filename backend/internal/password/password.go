// Package password implements the platform password policy and Argon2id
// hashing (docs/architecture/console-identity.md §1):
//
//   - minimum 12 characters, no character-class complexity rules;
//   - rejects a common weak-password list and passwords containing the
//     email's local part;
//   - Argon2id with OWASP-recommended parameters and a per-password random
//     salt, encoded in the PHC string format
//     `$argon2id$v=19$m=65536,t=3,p=4$<salt>$<hash>` (base64 raw std).
package password

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
)

// Policy constants.
const (
	// MinLength is the minimum password length in characters.
	MinLength = 12
	// MinLocalPartLen is the minimum email local-part length that is checked
	// against the password (shorter local parts would reject too much).
	MinLocalPartLen = 3
)

// Argon2id parameters (OWASP recommended: m=64MiB, t=3, p=4).
const (
	argonTime    uint32 = 3
	argonMemory  uint32 = 64 * 1024
	argonThreads uint8  = 4
	argonKeyLen  uint32 = 32
	argonSaltLen        = 16
)

// weakPasswords is the common weak-password list (lower-cased). Passwords are
// compared case-insensitively; simple sequences and dictionary words are
// included. Kept short on purpose: the policy is a floor, not a strength meter.
var weakPasswords = map[string]bool{
	"password":            true,
	"password1":           true,
	"password123":         true,
	"password1234":        true,
	"password12345":       true,
	"password123456":      true,
	"123456789012":        true,
	"1234567890123":       true,
	"12345678901234":      true,
	"123456789012345":     true,
	"qwertyuiop123":       true,
	"qwertyuiop12":        true,
	"qwerty123456":        true,
	"qwertyuiop1234":      true,
	"letmein12345":        true,
	"letmein123456":       true,
	"welcome123456":       true,
	"welcome12345":        true,
	"admin123456":         true,
	"admin12345678":       true,
	"iloveyou1234":        true,
	"abc123456789":        true,
	"abcd12345678":        true,
	"changeme1234":        true,
	"changeme12345":       true,
	"passw0rd1234":        true,
	"passw0rd12345":       true,
	"correcthorsebattery": true,
	"qwertyuiop":          true,
	"1q2w3e4r5t6y":        true,
	"1qaz2wsx3edc":        true,
	"zaq12wsx":            true,
	"q1w2e3r4t5y6":        true,
	"asdfghjkl123":        true,
	"letmein123":          true,
	"welcome123":          true,
	"admin123":            true,
	"root123456":          true,
	"passw0rd":            true,
	"iloveyou123":         true,
	"monkey123456":        true,
	"dragon123456":        true,
	"football1234":        true,
	"baseball1234":        true,
	"superman1234":        true,
	"trustno1":            true,
	"sunshine1234":        true,
}

// ErrInvalidHash is returned by Verify for a malformed PHC string.
var ErrInvalidHash = errors.New("password: invalid hash encoding")

// PolicyError is a password-policy failure (too short, weak, contains email).
type PolicyError struct{ Reason string }

func (e *PolicyError) Error() string { return e.Reason }

// ValidatePolicy enforces the password policy: length >= 12, not in the weak
// list, and must not contain the email's local part (case-insensitive).
// An empty email skips the local-part check.
func ValidatePolicy(pw, email string) error {
	if len([]rune(pw)) < MinLength {
		return &PolicyError{Reason: fmt.Sprintf("password must be at least %d characters", MinLength)}
	}
	if weakPasswords[strings.ToLower(pw)] {
		return &PolicyError{Reason: "password is too weak (common password)"}
	}
	if local := emailLocalPart(email); len([]rune(local)) >= MinLocalPartLen {
		if strings.Contains(strings.ToLower(pw), strings.ToLower(local)) {
			return &PolicyError{Reason: "password must not contain the email address"}
		}
	}
	return nil
}

func emailLocalPart(email string) string {
	at := strings.IndexByte(email, '@')
	if at <= 0 {
		return ""
	}
	return email[:at]
}

// Hash returns the Argon2id PHC-encoded hash of pw with a fresh random salt.
func Hash(pw string) (string, error) {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("password: generate salt: %w", err)
	}
	sum := argon2.IDKey([]byte(pw), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(sum)), nil
}

// Verify reports whether pw matches the PHC-encoded hash. A malformed encoding
// returns ErrInvalidHash.
func Verify(pw, encoded string) (bool, error) {
	parts := strings.Split(encoded, "$")
	// "", "argon2id", "v=19", "m=..,t=..,p=..", salt, hash
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return false, ErrInvalidHash
	}
	if parts[2] != fmt.Sprintf("v=%d", argon2.Version) {
		return false, ErrInvalidHash
	}
	var memory, timeCost uint32
	var threads uint8
	for _, kv := range strings.Split(parts[3], ",") {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			return false, ErrInvalidHash
		}
		n, err := strconv.ParseUint(v, 10, 32)
		if err != nil {
			return false, ErrInvalidHash
		}
		switch k {
		case "m":
			memory = uint32(n)
		case "t":
			timeCost = uint32(n)
		case "p":
			if n > 255 {
				return false, ErrInvalidHash
			}
			threads = uint8(n)
		default:
			return false, ErrInvalidHash
		}
	}
	if memory == 0 || timeCost == 0 || threads == 0 {
		return false, ErrInvalidHash
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) == 0 {
		return false, ErrInvalidHash
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(want) == 0 {
		return false, ErrInvalidHash
	}
	got := argon2.IDKey([]byte(pw), salt, timeCost, memory, threads, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}
