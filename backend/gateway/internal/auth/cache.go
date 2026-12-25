// Package auth implements the gateway API-key authentication step
// (docs/architecture/data-plane-gateway.md §2, docs/operations/testing-strategy.md
// T-AUTH-02 / T-AUTH-03): `Authorization: Bearer sk-...` validated against a
// single Redis GET of `apikey:auth:<sha256>` (positive cache 60s, negative
// cache 5s), falling back to PostgreSQL when the cache misses or Redis fails
// (fail-closed: PG is authoritative; PG failures yield 503).
//
// Redis cache entry format (value of `apikey:auth:<sha256>`, JSON):
//
//	{
//	  "not_found": false,
//	  "key_id": "key_...",
//	  "project_id": "prj_...",
//	  "org_id": "org_...",
//	  "status": "active",          // api_keys.status: active|disabled|revoked
//	  "expires_at": "2026-...",    // RFC3339 or null
//	  "project_status": "active",  // projects.status: active|archived|deleted
//	  "org_status": "active"       // organizations.status: active|suspended|deleted
//	}
//
// A negative entry is exactly {"not_found":true}. Decisions (revoked,
// disabled, expired, archived project, suspended org) are evaluated on every
// read against the current clock, so a cached entry respects key expiry.
// Control-plane/ops writers that change a key's status or delete a project
// must delete the cache key (CacheKey(HashToken(token)) — or by key hash).
package auth

import (
	"encoding/json"
	"time"
)

// CacheKeyPrefix is the Redis key prefix for API-key auth cache entries.
const CacheKeyPrefix = "apikey:auth:"

// CacheKey returns the Redis key holding the auth cache entry for a key hash
// (the hex SHA-256 produced by HashToken).
func CacheKey(hash string) string { return CacheKeyPrefix + hash }

// CacheEntry is the JSON value stored at apikey:auth:<sha256>.
type CacheEntry struct {
	// NotFound marks a negative cache entry (unknown or deleted key).
	NotFound      bool       `json:"not_found,omitempty"`
	KeyID         string     `json:"key_id,omitempty"`
	ProjectID     string     `json:"project_id,omitempty"`
	OrgID         string     `json:"org_id,omitempty"`
	Status        string     `json:"status,omitempty"`
	ExpiresAt     *time.Time `json:"expires_at,omitempty"`
	ProjectStatus string     `json:"project_status,omitempty"`
	OrgStatus     string     `json:"org_status,omitempty"`
}

// encode renders the entry as compact JSON for the Redis value.
func (e CacheEntry) encode() (string, error) {
	b, err := json.Marshal(e)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// decodeCacheEntry parses a cached JSON value.
func decodeCacheEntry(raw string) (CacheEntry, bool) {
	var e CacheEntry
	if raw == "" {
		return e, false
	}
	if err := json.Unmarshal([]byte(raw), &e); err != nil {
		return e, false
	}
	// A non-negative entry must carry a key id; anything else is treated as a
	// cache miss and re-read from PG.
	if !e.NotFound && e.KeyID == "" {
		return e, false
	}
	return e, true
}
