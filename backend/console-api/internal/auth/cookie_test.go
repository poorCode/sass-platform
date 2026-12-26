package auth_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/poorCode/sass-platform/backend/console-api/internal/auth"
)

func TestSessionCookie_MatchesGoldenAttributes(t *testing.T) {
	t.Parallel()
	rec := &goldenCookie{}
	st := &auth.SessionToken{Token: "SESSION_TOKEN", MaxAge: 43200}
	c := auth.SessionCookieFor(st, true)
	// Set-Cookie string must match the golden fixture byte-for-byte.
	rec.SetCookie(c)
	golden, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "golden", "console", "set_cookie_session.txt"))
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	if got, want := rec.header, strings.TrimSpace(string(golden)); got != want {
		t.Fatalf("Set-Cookie = %q, want golden %q", got, want)
	}
	if c.Name != auth.SessionCookieName || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.Path != "/" {
		t.Fatalf("cookie attributes wrong: %+v", c)
	}
}

func TestClearSessionCookie_MatchesGolden(t *testing.T) {
	t.Parallel()
	rec := &goldenCookie{}
	rec.SetCookie(auth.ClearSessionCookie(true))
	golden, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "golden", "console", "set_cookie_clear.txt"))
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	if got, want := rec.header, strings.TrimSpace(string(golden)); got != want {
		t.Fatalf("clear Set-Cookie = %q, want golden %q", got, want)
	}
	c := auth.ClearSessionCookie(true)
	if c.MaxAge != -1 {
		t.Fatalf("clear cookie MaxAge = %d, want -1", c.MaxAge)
	}
}

func TestDeriveCSRF_IsStableHMACOfTokenHash(t *testing.T) {
	t.Parallel()
	secret := "session-secret-value"
	tokenHash := "abc123"
	got := auth.DeriveCSRF(secret, tokenHash)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(tokenHash))
	want := hex.EncodeToString(mac.Sum(nil))
	if got != want {
		t.Fatalf("DeriveCSRF = %q, want %q", got, want)
	}
	if auth.DeriveCSRF(secret, tokenHash) != got {
		t.Fatal("DeriveCSRF is not deterministic")
	}
	if auth.DeriveCSRF(secret, "other-hash") == got {
		t.Fatal("DeriveCSRF does not depend on the token hash")
	}
	if auth.DeriveCSRF("other-secret", tokenHash) == got {
		t.Fatal("DeriveCSRF does not depend on the secret")
	}
}

// goldenCookie is a tiny http.ResponseWriter fragment to capture Set-Cookie.
type goldenCookie struct {
	header string
}

func (g *goldenCookie) SetCookie(c *http.Cookie) { g.header = c.String() }
