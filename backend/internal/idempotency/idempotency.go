// Package idempotency implements the console-api Idempotency-Key contract
// (docs/api/console-api.md §6, T-AUTH-09).
//
// Create-like POSTs (create Project, create API Key, create Invitation, rotate
// Key, create Export) accept an optional `Idempotency-Key` request header of at
// most MaxKeyLength characters. The store keeps, for 24 hours, a Redis record
// keyed by (org_id, endpoint, key) holding the SHA-256 hash of the request body
// and, once the request succeeds, the response (status, headers and body):
//
//   - no header: no dedupe, every request executes;
//   - same key + same body: the original response is replayed without
//     executing the handler again;
//   - same key + different body: 409 idempotency_conflict;
//   - a concurrent request with the same key while the first is in flight
//     waits briefly for the original response and then replays it, or
//     conflicts if its body differs;
//   - error responses (status >= 400) release the claim so the client may
//     retry with the same key.
//
// The store is a deep module: Wrap is the HTTP seam (a go-zero rest.Middleware
// compatible http.HandlerFunc wrapper that reads the org from the session via
// an injected orgID func); Store is the explicit Begin/Complete/Abort seam for
// non-HTTP callers.
package idempotency

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/zeromicro/go-zero/core/logx"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

const (
	// Header is the optional request header carrying the idempotency key.
	Header = "Idempotency-Key"
	// MaxKeyLength is the maximum accepted Idempotency-Key length.
	MaxKeyLength = 128
	// TTL is how long a completed response is replayable (24 hours).
	TTL = 24 * time.Hour
	// RedisPrefix namespaces the idempotency records in Redis.
	RedisPrefix = "idempotency:"
	// lockTTL bounds an abandoned in-flight claim (a crashed request releases
	// its claim automatically after lockTTL).
	lockTTL = 60 * time.Second
	// waitPoll and waitAttempts bound how long a concurrent duplicate waits
	// for the in-flight original response (about 500 milliseconds).
	waitPoll     = 25 * time.Millisecond
	waitAttempts = 20
)

// Result is the outcome of Begin.
type Result int

const (
	// ResultMiss means the key is free: the caller owns the claim and must
	// call Complete or Abort.
	ResultMiss Result = iota
	// ResultReplay means a completed response is stored for the same key and
	// body; Response carries it.
	ResultReplay
	// ResultConflict means the key was reused with a different body (or the
	// original is still in flight); return 409 idempotency_conflict.
	ResultConflict
)

// Response is the stored response replayed for a duplicate request.
type Response struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    []byte            `json:"body"`
}

// record is the Redis-stored value for one idempotency key.
type record struct {
	State    string    `json:"state"` // "pending" | "complete"
	BodyHash string    `json:"body_hash"`
	Response *Response `json:"response,omitempty"`
}

// Store is the Redis-backed idempotency record store. A nil *redis.Redis
// disables dedupe (every Begin is a miss, Complete/Abort no-ops).
type Store struct {
	rds *redis.Redis
}

// NewStore creates a Store backed by rds.
func NewStore(rds *redis.Redis) *Store { return &Store{rds: rds} }

// RedisKey returns the Redis key for (orgID, endpoint, key):
// `idempotency:<org_id>:<sha256(endpoint + "\n" + key)>`. The endpoint and the
// client key are hashed so arbitrary header content never becomes a Redis key
// and cannot collide across endpoints.
func RedisKey(orgID, endpoint, key string) string {
	sum := sha256.Sum256([]byte(endpoint + "\n" + key))
	return RedisPrefix + orgID + ":" + hex.EncodeToString(sum[:])
}

// BodyHash returns the lowercase hex SHA-256 of a request body.
func BodyHash(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// claimScript atomically claims the key if it does not exist:
//
//	ARGV[1] = body hash, ARGV[2] = lock TTL in milliseconds
//	-> 1 when claimed (caller owns it), 0 when the key already exists.
const claimScript = `
if redis.call('EXISTS', KEYS[1]) == 1 then
  return 0
end
redis.call('SET', KEYS[1], ARGV[1], 'PX', ARGV[2])
return 1
`

// completeScript replaces a pending claim owned by the caller with the final
// record, or refreshes an existing complete record with the same body (so a
// retried request that re-executed after a race extends the same response):
//
//	ARGV[1] = expected body hash, ARGV[2] = new state JSON, ARGV[3] = TTL ms
//	-> 1 on success, 0 when the key is missing or owned by another body.
const completeScript = `
local cur = redis.call('GET', KEYS[1])
if not cur then
  return 0
end
local ok, rec = pcall(cjson.decode, cur)
if not ok or type(rec) ~= 'table' then
  return 0
end
if rec.body_hash ~= ARGV[1] then
  return 0
end
redis.call('SET', KEYS[1], ARGV[2], 'PX', ARGV[3])
return 1
`

// abortScript deletes a *pending* claim only when it belongs to the caller
// (never deletes a completed response):
//
//	ARGV[1] = expected body hash
//	-> 1 when deleted, 0 otherwise.
const abortScript = `
local cur = redis.call('GET', KEYS[1])
if not cur then
  return 0
end
local ok, rec = pcall(cjson.decode, cur)
if not ok or type(rec) ~= 'table' then
  return 0
end
if rec.state == 'pending' and rec.body_hash == ARGV[1] then
  redis.call('DEL', KEYS[1])
  return 1
end
return 0
`

// pendingValue builds the initial claim record for bodyHash.
func pendingValue(bodyHash string) string {
	b, _ := json.Marshal(record{State: "pending", BodyHash: bodyHash})
	return string(b)
}

// Begin attempts to claim (orgID, endpoint, key) for a request whose body has
// hash bodyHash. On ResultMiss the caller owns the claim and must call
// Complete (on success) or Abort (on failure). On ResultReplay the returned
// Response is the stored original response. On ResultConflict the key was
// reused with a different body or the original is still in flight after the
// wait window.
func (s *Store) Begin(ctx context.Context, orgID, endpoint, key, bodyHash string) (Result, *Response, error) {
	if s == nil || s.rds == nil {
		return ResultMiss, nil, nil
	}
	rk := RedisKey(orgID, endpoint, key)
	claimed, err := s.claim(ctx, rk, bodyHash)
	if err != nil {
		return 0, nil, err
	}
	deadline := time.Now().Add(time.Duration(waitAttempts) * waitPoll)
	for {
		if claimed {
			return ResultMiss, nil, nil
		}
		rec, exists, err := s.read(ctx, rk)
		if err != nil {
			return 0, nil, err
		}
		if exists && rec.State == "complete" && rec.Response != nil {
			if rec.BodyHash != bodyHash {
				return ResultConflict, nil, nil
			}
			return ResultReplay, rec.Response, nil
		}
		if exists && rec.BodyHash != bodyHash {
			return ResultConflict, nil, nil
		}
		// In-flight (pending) or disappeared between claim and read: wait for
		// the original request to finish, then re-attempt the claim.
		if time.Now().After(deadline) {
			if exists {
				// Still pending after the wait window: another request with
				// the same key is in flight; report a conflict rather than
				// executing twice.
				return ResultConflict, nil, nil
			}
			return ResultMiss, nil, nil
		}
		select {
		case <-ctx.Done():
			return 0, nil, ctx.Err()
		case <-time.After(waitPoll):
		}
		claimed, err = s.claim(ctx, rk, bodyHash)
		if err != nil {
			return 0, nil, err
		}
	}
}

func (s *Store) claim(ctx context.Context, rk, bodyHash string) (bool, error) {
	res, err := s.rds.EvalCtx(ctx, claimScript, []string{rk}, pendingValue(bodyHash), lockTTL.Milliseconds())
	if err != nil {
		return false, fmt.Errorf("idempotency: claim: %w", err)
	}
	n, _ := res.(int64)
	return n == 1, nil
}

func (s *Store) read(ctx context.Context, rk string) (record, bool, error) {
	raw, err := s.rds.GetCtx(ctx, rk)
	if err != nil {
		return record{}, false, fmt.Errorf("idempotency: read record: %w", err)
	}
	if raw == "" {
		return record{}, false, nil
	}
	var rec record
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return record{}, false, fmt.Errorf("idempotency: decode record: %w", err)
	}
	return rec, true, nil
}

// Complete stores the successful response for a claimed key (TTL 24h). It is
// a no-op when the store or Redis is nil, and returns an error when the claim
// is no longer held by bodyHash.
func (s *Store) Complete(ctx context.Context, orgID, endpoint, key, bodyHash string, resp Response) error {
	if s == nil || s.rds == nil {
		return nil
	}
	rec := record{State: "complete", BodyHash: bodyHash, Response: &resp}
	b, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("idempotency: encode record: %w", err)
	}
	rk := RedisKey(orgID, endpoint, key)
	res, err := s.rds.EvalCtx(ctx, completeScript, []string{rk}, bodyHash, string(b), TTL.Milliseconds())
	if err != nil {
		return fmt.Errorf("idempotency: complete: %w", err)
	}
	if n, _ := res.(int64); n != 1 {
		return errors.New("idempotency: claim lost or body mismatch")
	}
	return nil
}

// Abort releases a pending claim owned by bodyHash so the client may retry
// with the same key after an error response. Never removes a completed record.
func (s *Store) Abort(ctx context.Context, orgID, endpoint, key, bodyHash string) error {
	if s == nil || s.rds == nil {
		return nil
	}
	rk := RedisKey(orgID, endpoint, key)
	if _, err := s.rds.EvalCtx(ctx, abortScript, []string{rk}, bodyHash); err != nil {
		return fmt.Errorf("idempotency: abort: %w", err)
	}
	return nil
}

// ValidateKey checks the Idempotency-Key header value: empty means the header
// is absent (no dedupe); otherwise it must be at most MaxKeyLength characters
// and must not contain control characters.
func ValidateKey(key string) error {
	if key == "" {
		return nil
	}
	if len(key) > MaxKeyLength {
		return apperror.ValidationFailed("Idempotency-Key", "Idempotency-Key must be at most 128 characters")
	}
	for i := 0; i < len(key); i++ {
		if key[i] < 0x20 || key[i] == 0x7f {
			return apperror.ValidationFailed("Idempotency-Key", "Idempotency-Key contains invalid characters")
		}
	}
	return nil
}

// replayHeaders are the response headers frozen with the stored response.
// Volatile per-request headers (x-request-id, Date, etc.) are deliberately
// excluded so a replay carries the fresh request's id.
var replayHeaders = []string{"Content-Type"}

// capturingWriter records a handler response so it can be stored and replayed.
type capturingWriter struct {
	header      http.Header
	body        bytes.Buffer
	status      int
	wroteHeader bool
}

func newCapturingWriter() *capturingWriter {
	return &capturingWriter{header: make(http.Header), status: http.StatusOK}
}

func (c *capturingWriter) Header() http.Header { return c.header }

func (c *capturingWriter) WriteHeader(code int) {
	if c.wroteHeader {
		return
	}
	c.status = code
	c.wroteHeader = true
}

func (c *capturingWriter) Write(b []byte) (int, error) {
	if !c.wroteHeader {
		c.wroteHeader = true
		c.status = http.StatusOK
	}
	return c.body.Write(b)
}

// Wrap returns an http.HandlerFunc wrapper implementing the Idempotency-Key
// contract for one endpoint. endpoint is a stable identifier such as
// "POST /console/api/projects" (namespacing the key per endpoint); orgID is
// called per request and should return the session's current org (an empty
// org disables dedupe). When the Idempotency-Key header is absent (or rds is
// nil) the handler runs normally with the original body. Successful responses
// (status < 400) are stored and replayed; error responses release the claim.
//
// Tail is the wrapped handler; go-zero route middleware is declared as
// idempotency.Wrap(...)(next).
func Wrap(rds *redis.Redis, endpoint string, orgID func(*http.Request) string, next http.HandlerFunc) http.HandlerFunc {
	store := NewStore(rds)
	return func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get(Header)
		if key == "" || rds == nil {
			next(w, r)
			return
		}
		if err := ValidateKey(key); err != nil {
			apperror.Write(w, r, err)
			return
		}
		org := ""
		if orgID != nil {
			org = orgID(r)
		}
		if org == "" {
			next(w, r)
			return
		}
		var rawBody []byte
		if r.Body != nil {
			b, err := io.ReadAll(r.Body)
			if err != nil {
				apperror.Write(w, r, apperror.InvalidRequest("The request body could not be read."))
				return
			}
			rawBody = b
		}
		r.Body = io.NopCloser(bytes.NewReader(rawBody))
		bodyHash := BodyHash(rawBody)
		// Scope the key to the concrete request path as well as the route
		// label, so the same Idempotency-Key used against a different
		// resource (e.g. /projects/prj_a/keys vs /projects/prj_b/keys, or
		// /keys/key_a/rotate vs /keys/key_b/rotate) never replays another
		// resource's response.
		ep := endpoint
		if r.URL != nil && r.URL.Path != "" {
			ep = endpoint + " " + r.URL.Path
		}

		res, stored, err := store.Begin(r.Context(), org, ep, key, bodyHash)
		if err != nil {
			logx.WithContext(r.Context()).Errorf("idempotency: begin: %v", err)
			apperror.Write(w, r, apperror.New("internal_error", ""))
			return
		}
		switch res {
		case ResultReplay:
			for _, h := range replayHeaders {
				if v := stored.Headers[h]; v != "" {
					w.Header().Set(h, v)
				}
			}
			w.WriteHeader(stored.Status)
			_, _ = w.Write(stored.Body)
			return
		case ResultConflict:
			apperror.Write(w, r, apperror.New("idempotency_conflict", ""))
			return
		}

		// Miss: run the handler against a capturing writer so a successful
		// response can be stored and flushed verbatim.
		cw := newCapturingWriter()
		next(cw, r)
		if cw.status >= 400 {
			// Errors are not cached: release the claim so the client may retry
			// with the same key (e.g. after fixing validation).
			if aerr := store.Abort(r.Context(), org, ep, key, bodyHash); aerr != nil {
				logx.WithContext(r.Context()).Errorf("idempotency: abort: %v", aerr)
			}
		} else {
			hdrs := make(map[string]string, len(replayHeaders))
			for _, h := range replayHeaders {
				if v := cw.header.Get(h); v != "" {
					hdrs[h] = v
				}
			}
			bodyCopy := append([]byte(nil), cw.body.Bytes()...)
			if cerr := store.Complete(r.Context(), org, ep, key, bodyHash, Response{
				Status: cw.status, Headers: hdrs, Body: bodyCopy,
			}); cerr != nil {
				// The business change already succeeded; log and still return
				// the original response. The claim TTL bounds the effect.
				logx.WithContext(r.Context()).Errorf("idempotency: complete: %v", cerr)
			}
		}
		for k, vals := range cw.header {
			if strings.EqualFold(k, "Content-Length") {
				continue
			}
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(cw.status)
		_, _ = w.Write(cw.body.Bytes())
	}
}
