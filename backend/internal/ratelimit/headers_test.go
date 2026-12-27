package ratelimit_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
	"github.com/poorCode/sass-platform/backend/internal/reqid"
)

// T-QL-07: every 429 carries both x-ratelimit-* groups (limit/remaining/reset
// for requests and tokens), error.message names the dimension and its limit,
// and param is null.
func TestRejectionResponses_CarryRateLimitHeadersAndEnvelope(t *testing.T) {
	t.Parallel()

	type headerCase struct {
		name      string
		quota     ratelimit.Quota
		reserve   int
		preFill   int // tokens reserved before the measured request
		holdLease bool
		wantCode  string
		wantMsg   []string
		wantRetry bool
	}
	cases := []headerCase{
		{
			name:      "concurrency",
			quota:     ratelimit.Quota{RPM: 10, TPM: 10000, Concurrency: 1, MonthlyTokenQuota: 10000},
			reserve:   10,
			holdLease: true,
			wantCode:  "concurrency_limit_exceeded",
			wantMsg:   []string{"Concurrency limit", "1"},
			wantRetry: true,
		},
		{
			name:      "rpm",
			quota:     ratelimit.Quota{RPM: 1, TPM: 10000, Concurrency: 10, MonthlyTokenQuota: 10000},
			preFill:   1,
			reserve:   10,
			wantCode:  "rate_limit_exceeded",
			wantMsg:   []string{"requests per minute", "1"},
			wantRetry: true,
		},
		{
			name:      "tpm",
			quota:     ratelimit.Quota{RPM: 10, TPM: 100, Concurrency: 10, MonthlyTokenQuota: 10000},
			preFill:   100,
			reserve:   10,
			wantCode:  "rate_limit_exceeded",
			wantMsg:   []string{"tokens per minute", "100"},
			wantRetry: true,
		},
		{
			name:      "monthly quota",
			quota:     ratelimit.Quota{RPM: 10, TPM: 10000, Concurrency: 10, MonthlyTokenQuota: 50},
			preFill:   50,
			reserve:   10,
			wantCode:  "quota_exceeded",
			wantMsg:   []string{"Monthly token quota", "50"},
			wantRetry: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rds := sharedRDS(t)
			pid := newProjectID(t)
			cleanupProject(t, rds, pid)
			l := ratelimit.New(rds, staticQuota(tc.quota), ratelimit.Config{})
			ctx := context.Background()

			// Pre-fill the dimension so the measured request is rejected.
			prefill := tc.preFill
			if tc.holdLease {
				pre, err := l.Acquire(ctx, ratelimit.AcquireInput{
					ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 0,
				})
				if err != nil {
					t.Fatal(err)
				}
				if !pre.Allowed {
					t.Fatalf("hold-lease acquire rejected: %s", pre.Dimension)
				}
				t.Cleanup(func() { _, _ = pre.Lease.Release(context.Background(), ratelimit.ReleaseUsage{Tokens: 0}) })
			} else if prefill > 0 {
				pre, err := l.Acquire(ctx, ratelimit.AcquireInput{
					ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: prefill,
				})
				if err != nil {
					t.Fatal(err)
				}
				if !pre.Allowed {
					t.Fatalf("prefill rejected: %s", pre.Dimension)
				}
				t.Cleanup(func() { _, _ = pre.Lease.Release(context.Background(), ratelimit.ReleaseUsage{Tokens: prefill}) })
			}
			res := mustAcquire(t, l, ratelimit.AcquireInput{
				ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: tc.reserve,
			})
			if res.Allowed {
				t.Fatalf("expected rejection (%s), got allowed", tc.name)
			}

			// Write the response exactly as the gateway would: apperror.Write
			// with Result.Error().
			rec := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			r = r.WithContext(reqid.WithContext(r.Context(), "req_tql07"))
			apperror.Write(rec, r, res.Error())

			if rec.Code != http.StatusTooManyRequests {
				t.Fatalf("status = %d, want 429", rec.Code)
			}
			// Two groups of x-ratelimit-* headers.
			for _, k := range []string{
				"x-ratelimit-limit-requests",
				"x-ratelimit-remaining-requests",
				"x-ratelimit-reset-requests",
				"x-ratelimit-limit-tokens",
				"x-ratelimit-remaining-tokens",
				"x-ratelimit-reset-tokens",
			} {
				if v := rec.Header().Get(k); v == "" {
					t.Errorf("missing header %s", k)
				}
			}
			if got := rec.Header().Get("x-ratelimit-limit-requests"); got != itoa(int64(tc.quota.RPM)) {
				t.Errorf("x-ratelimit-limit-requests = %q, want %d", got, tc.quota.RPM)
			}
			if got := rec.Header().Get("x-ratelimit-limit-tokens"); got != itoa(tc.quota.TPM) {
				t.Errorf("x-ratelimit-limit-tokens = %q, want %d", got, tc.quota.TPM)
			}

			if tc.wantRetry {
				if rec.Header().Get("Retry-After") == "" {
					t.Errorf("Retry-After missing for %s", tc.name)
				}
				if rec.Header().Get("retry-after-ms") == "" {
					t.Errorf("retry-after-ms missing for %s", tc.name)
				}
				if got := rec.Header().Get("x-should-retry"); got != "true" {
					t.Errorf("x-should-retry = %q, want true", got)
				}
			} else {
				if got := rec.Header().Get("Retry-After"); got != "" {
					t.Errorf("Retry-After = %q, want absent for quota_exceeded", got)
				}
				if got := rec.Header().Get("retry-after-ms"); got != "" {
					t.Errorf("retry-after-ms = %q, want absent for quota_exceeded", got)
				}
				if got := rec.Header().Get("x-should-retry"); got != "false" {
					t.Errorf("x-should-retry = %q, want false", got)
				}
			}

			// Envelope: code, type, param null, message with dimension + limit.
			var env struct {
				Error struct {
					Message   string  `json:"message"`
					Type      string  `json:"type"`
					Param     *string `json:"param"`
					Code      string  `json:"code"`
					RequestID string  `json:"request_id"`
				} `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				t.Fatalf("decode body %s: %v", rec.Body.String(), err)
			}
			if env.Error.Code != tc.wantCode {
				t.Errorf("code = %q, want %q", env.Error.Code, tc.wantCode)
			}
			if env.Error.Type != "rate_limit_error" {
				t.Errorf("type = %q, want rate_limit_error", env.Error.Type)
			}
			if env.Error.Param != nil {
				t.Errorf("param = %v, want null", *env.Error.Param)
			}
			if env.Error.RequestID != "req_tql07" {
				t.Errorf("request_id = %q", env.Error.RequestID)
			}
			for _, part := range tc.wantMsg {
				if !strings.Contains(env.Error.Message, part) {
					t.Errorf("message = %q, want it to contain %q", env.Error.Message, part)
				}
			}
		})
	}

	t.Run("allowed result carries only the six quota headers", func(t *testing.T) {
		rds := sharedRDS(t)
		pid := newProjectID(t)
		cleanupProject(t, rds, pid)
		l := ratelimit.New(rds, staticQuota(ratelimit.Quota{RPM: 10, TPM: 1000, Concurrency: 5, MonthlyTokenQuota: 1000}), ratelimit.Config{})
		res := mustAcquire(t, l, ratelimit.AcquireInput{ProjectID: pid, RequestID: newRequestID(t), ReserveTokens: 10})
		if !res.Allowed {
			t.Fatalf("rejected: %s", res.Dimension)
		}
		defer func() { _, _ = res.Lease.Release(context.Background(), ratelimit.ReleaseUsage{Tokens: 10}) }()
		if res.Error() != nil {
			t.Error("Error() != nil for allowed result")
		}
		h := res.Headers()
		if len(h) != 6 {
			t.Errorf("allowed Headers() = %v, want exactly the 6 x-ratelimit-* headers", h)
		}
		for _, forbidden := range []string{"Retry-After", "retry-after-ms", "x-should-retry"} {
			if _, ok := h[forbidden]; ok {
				t.Errorf("allowed Headers() unexpectedly contains %s", forbidden)
			}
		}
		if h["x-ratelimit-remaining-requests"] != "9" {
			t.Errorf("remaining-requests = %q, want 9", h["x-ratelimit-remaining-requests"])
		}
		if h["x-ratelimit-remaining-tokens"] != "990" {
			t.Errorf("remaining-tokens = %q, want 990", h["x-ratelimit-remaining-tokens"])
		}
	})

	t.Run("nil result is safe", func(t *testing.T) {
		var res *ratelimit.Result
		if res.Headers() != nil || res.RateLimitHeaders() != nil || res.Error() != nil {
			t.Fatal("nil Result methods must return nil")
		}
	})
}
