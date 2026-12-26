package password_test

import (
	"strings"
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/password"
)

func TestHash_ProducesArgon2idPHCStringAndVerifies(t *testing.T) {
	t.Parallel()
	h, err := password.Hash("correct-horse-battery")
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}
	if !strings.HasPrefix(h, "$argon2id$v=19$") {
		t.Fatalf("hash = %q, want argon2id PHC string", h)
	}
	if strings.Contains(h, "correct-horse-battery") {
		t.Fatal("hash contains the plaintext password")
	}
	// Per-user salt: hashing the same password twice yields different encodings.
	h2, err := password.Hash("correct-horse-battery")
	if err != nil {
		t.Fatal(err)
	}
	if h == h2 {
		t.Fatal("two hashes of the same password are identical (salt is not per-hash)")
	}
	ok, err := password.Verify("correct-horse-battery", h)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if !ok {
		t.Fatal("Verify rejected the correct password")
	}
	ok, err = password.Verify("wrong-horse-battery", h)
	if err != nil {
		t.Fatalf("Verify wrong: %v", err)
	}
	if ok {
		t.Fatal("Verify accepted a wrong password")
	}
}

func TestVerify_RejectsMalformedEncodings(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{
		"",
		"plain-text",
		"$argon2id$v=19$m=65536,t=3,p=4$notbase64$notbase64",
		"$argon2i$v=19$m=65536,t=3,p=4$c2FsdA$aGFzaA",
		"$argon2id$v=19$m=bad,t=3,p=4$c2FsdA$aGFzaA",
	} {
		if ok, err := password.Verify("anything", bad); ok || err == nil {
			t.Errorf("Verify(%q): ok=%v err=%v, want error", bad, ok, err)
		}
	}
}

func TestValidatePolicy_LengthWeakListAndEmailLocalPart(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		password string
		email    string
		wantErr  string
	}{
		{"ok", "correct-horse-battery", "alice@example.com", ""},
		{"exactly 12 chars", "abcdefghijkl", "alice@example.com", ""},
		{"too short", "short-pass", "alice@example.com", "12"},
		{"weak common password", "password1234", "alice@example.com", "weak"},
		{"weak common password long", "123456789012", "alice@example.com", "weak"},
		{"contains email local part", "x-alice-secret-pass", "alice@example.com", "email"},
		{"contains email local part case-insensitive", "x-Alice-1234567890", "alice@example.com", "email"},
		{"email local part too short is ignored", "a-correct-horse", "a@example.com", ""},
		{"empty email", "correct-horse-battery", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := password.ValidatePolicy(tc.password, tc.email)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("ValidatePolicy(%q, %q) = %v, want nil", tc.password, tc.email, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("ValidatePolicy(%q, %q) = nil, want error containing %q", tc.password, tc.email, tc.wantErr)
			}
			if !strings.Contains(strings.ToLower(err.Error()), tc.wantErr) {
				t.Fatalf("error = %q, want substring %q", err.Error(), tc.wantErr)
			}
		})
	}
}
