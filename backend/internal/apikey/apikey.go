// Package apikey is the canonical shared API Key convention for the control
// plane (console-api), the data plane (gateway) and any background workers:
// key generation, hashing, format validation, last4 derivation, and the Redis
// auth-cache key/entry convention (ADR-0003).
//
// Key format (GLOSSARY.md API Key, T-AUTH-01): `sk-` followed by exactly 43
// base62 characters (32 bytes of CSPRNG entropy, ~256 bits), opaque and not
// self-describing. Only the lowercase hex SHA-256 hash and the last 4
// characters are persisted; the plaintext is returned to the caller exactly
// once on create and rotate.
//
// Gateway auth cache (ADR-0003, docs/architecture/data-plane-gateway.md §2,
// T-AUTH-03): the gateway performs a single Redis GET on
// `apikey:auth:<sha256>`; a miss (or Redis error) falls back to PostgreSQL and
// refills the cache. Positive entries live for AuthCachePositiveTTL (60s),
// negative entries (unknown key) for AuthCacheNegativeTTL (5s) and use the
// sentinel value AuthCacheNegativeValue so "cached not-found" is
// distinguishable from the empty string returned by a cache miss. The control
// plane deletes `apikey:auth:<hash>` in the same request that commits a key
// state change (create/disable/enable/rotate/revoke/delete, and all keys of
// an archived/deleted project) via InvalidateAuthCache; a missed delete is
// bounded by the 60s positive TTL.
//
// The auth service and the gateway share this package; IMP-10 (gateway)
// imports it rather than redefining the key or cache-key format.
package apikey

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/zeromicro/go-zero/core/stores/redis"
)

const (
	// Prefix is the public API Key prefix.
	Prefix = "sk-"
	// BodyLength is the number of base62 characters after the prefix.
	BodyLength = 43
	// KeyLength is the full plaintext key length (Prefix + BodyLength).
	KeyLength = len(Prefix) + BodyLength
	// HashLength is the lowercase hex SHA-256 length.
	HashLength = 64
	// AuthCachePrefix prefixes the gateway auth-cache Redis keys.
	AuthCachePrefix = "apikey:auth:"
	// AuthCachePositiveTTL is the positive cache TTL (ADR-0003).
	AuthCachePositiveTTL = 60 * time.Second
	// AuthCacheNegativeTTL is the negative cache TTL (ADR-0003).
	AuthCacheNegativeTTL = 5 * time.Second
	// AuthCacheNegativeValue is the sentinel stored for an unknown key; the
	// empty string is never stored because it means "cache miss" on GET.
	AuthCacheNegativeValue = "!not_found"
)

const base62Alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// Generate returns a fresh API key plaintext (`sk-` + 43 base62), its SHA-256
// hex hash and its last 4 characters. The plaintext is never stored.
func Generate() (key, hash, last4 string) {
	body := randomBase62(BodyLength)
	key = Prefix + body
	return key, Hash(key), key[len(key)-4:]
}

// Hash returns the lowercase hex SHA-256 of the full plaintext key. This is
// the storage form and the gateway auth-cache key suffix.
func Hash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// Last4 returns the last 4 characters of the plaintext key for display
// (`sk-…xxxx`).
func Last4(key string) string {
	if len(key) <= 4 {
		return key
	}
	return key[len(key)-4:]
}

// IsValid reports whether s is `sk-` followed by exactly 43 base62 characters.
func IsValid(s string) bool {
	if len(s) != KeyLength {
		return false
	}
	if s[:len(Prefix)] != Prefix {
		return false
	}
	for i := len(Prefix); i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')) {
			return false
		}
	}
	return true
}

// AuthCacheKey returns the gateway auth-cache Redis key for a key hash:
// `apikey:auth:<sha256>`.
func AuthCacheKey(hash string) string { return AuthCachePrefix + hash }

// Key kinds carried by AuthCacheEntry.KeyKind. An empty KeyKind (or any value
// other than KeyKindPersonal) is a Project API Key, so cache entries written
// before personal keys existed remain valid.
const (
	KeyKindProject  = "project"
	KeyKindPersonal = "personal"
)

// AuthCacheEntry is the positive cache payload read by the gateway. It carries
// everything the auth decision needs (key, project and org status plus
// expires_at) so the hot path decides without extra lookups; expires_at is
// evaluated per request for Project API Keys and never changes the stored key
// status. Personal API Keys have no expiry (active -> revoked terminal only),
// so their entries leave ExpiresAt nil.
//
// Personal API Keys (ADR-0023) additionally carry KeyKind="personal", the
// owning UserID, and the MembershipStatus / UserStatus evaluated on every read
// so membership removal or user disable takes effect as soon as the cache
// entry is refreshed or invalidated. The fields are omitempty and the decoder
// tolerates their absence (old project-key entries decode as KeyKind "").
type AuthCacheEntry struct {
	KeyID            string     `json:"key_id"`
	KeyKind          string     `json:"key_kind,omitempty"`
	OrgID            string     `json:"org_id"`
	ProjectID        string     `json:"project_id"`
	UserID           string     `json:"user_id,omitempty"`
	KeyStatus        string     `json:"status"`
	ProjectStatus    string     `json:"project_status"`
	OrgStatus        string     `json:"org_status"`
	MembershipStatus string     `json:"membership_status,omitempty"`
	UserStatus       string     `json:"user_status,omitempty"`
	ExpiresAt        *time.Time `json:"expires_at,omitempty"`
	Last4            string     `json:"last4,omitempty"`
}

// IsPersonal reports whether the entry describes a Personal API Key.
func (e AuthCacheEntry) IsPersonal() bool { return e.KeyKind == KeyKindPersonal }

// EncodeAuthCacheEntry serializes a positive auth-cache entry for Redis.
func EncodeAuthCacheEntry(e AuthCacheEntry) string {
	b, err := json.Marshal(e)
	if err != nil {
		// AuthCacheEntry contains only strings and a time pointer; marshaling
		// cannot fail. Fall back to the negative sentinel so the gateway
		// refetches from PostgreSQL.
		return AuthCacheNegativeValue
	}
	return string(b)
}

// DecodeAuthCacheEntry parses a raw Redis value for an auth-cache key. found
// is true when the value is a positive entry; found is false with a nil error
// when the value is the negative-cache sentinel; a malformed value returns an
// error so the caller can treat it as a miss and refill from PostgreSQL.
func DecodeAuthCacheEntry(raw string) (entry AuthCacheEntry, found bool, err error) {
	if raw == "" {
		return AuthCacheEntry{}, false, nil
	}
	if raw == AuthCacheNegativeValue {
		return AuthCacheEntry{}, false, nil
	}
	if err := json.Unmarshal([]byte(raw), &entry); err != nil {
		return AuthCacheEntry{}, false, err
	}
	return entry, true, nil
}

// ErrNilRedis is returned by InvalidateAuthCache when a Redis client is
// required but nil; InvalidateAuthCache itself treats a nil client as a no-op
// (the cache is an optimization, PG remains authoritative).
var ErrNilRedis = errors.New("apikey: nil redis")

// InvalidateAuthCache deletes the gateway auth-cache entries for the given
// key hashes. Call it in the same request that commits a key status change
// (create, disable, enable, rotate, revoke, delete) or a project archive /
// delete (all its keys) so the gateway sees the new state immediately; the
// 60s positive TTL bounds staleness if a delete is missed (ADR-0003). A nil
// Redis client is a no-op. Errors from Redis are returned so callers can log
// them; the business change is already committed.
func InvalidateAuthCache(ctx context.Context, rds *redis.Redis, hashes ...string) error {
	if rds == nil || len(hashes) == 0 {
		return nil
	}
	keys := make([]string, 0, len(hashes))
	for _, h := range hashes {
		if h == "" {
			continue
		}
		keys = append(keys, AuthCacheKey(h))
	}
	if len(keys) == 0 {
		return nil
	}
	if _, err := rds.DelCtx(ctx, keys...); err != nil {
		return err
	}
	return nil
}

// randomBase62 returns n characters drawn uniformly from the base62 alphabet
// via rejection sampling over crypto/rand.
func randomBase62(n int) string {
	out := make([]byte, n)
	buf := make([]byte, 2)
	for i := 0; i < n; i++ {
		for {
			if _, err := rand.Read(buf); err != nil {
				panic("apikey: crypto/rand failed: " + err.Error())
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
