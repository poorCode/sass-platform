package ratelimit_test

import (
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/estimator"
	"github.com/poorCode/sass-platform/backend/internal/ratelimit"
)

func TestDefaultQuota(t *testing.T) {
	t.Parallel()
	q := ratelimit.DefaultQuota()
	if q.RPM != 600 || q.TPM != 200000 || q.Concurrency != 50 || q.MonthlyTokenQuota != 10000000 {
		t.Fatalf("DefaultQuota() = %+v, want RPM 600 / TPM 200000 / concurrency 50 / monthly 10000000", q)
	}
}

func TestNewAppliesDefaultsAndOverrides(t *testing.T) {
	t.Parallel()

	l := ratelimit.New(nil, nil, ratelimit.Config{})
	cfg := l.Config()
	if cfg.DefaultQuota != ratelimit.DefaultQuota() {
		t.Errorf("DefaultQuota = %+v, want platform defaults", cfg.DefaultQuota)
	}
	if cfg.Window != 60*time.Second {
		t.Errorf("Window = %v, want 60s", cfg.Window)
	}
	if cfg.SliceDuration != time.Second {
		t.Errorf("SliceDuration = %v, want 1s", cfg.SliceDuration)
	}
	if cfg.LeaseTTL != 120*time.Second {
		t.Errorf("LeaseTTL = %v, want 120s", cfg.LeaseTTL)
	}
	if cfg.HeartbeatInterval != 30*time.Second {
		t.Errorf("HeartbeatInterval = %v, want 30s", cfg.HeartbeatInterval)
	}
	if cfg.QuotaCacheTTL <= 0 {
		t.Errorf("QuotaCacheTTL = %v, want positive default", cfg.QuotaCacheTTL)
	}

	// Per-environment override: only the fields set are overridden; zero fields
	// keep the platform defaults.
	l2 := ratelimit.New(nil, nil, ratelimit.Config{DefaultQuota: ratelimit.Quota{TPM: 1234}})
	q := l2.Config().DefaultQuota
	if q.RPM != 600 || q.TPM != 1234 || q.Concurrency != 50 || q.MonthlyTokenQuota != 10000000 {
		t.Errorf("overridden DefaultQuota = %+v", q)
	}

	// A heartbeat interval at or beyond the lease TTL would let leases expire
	// between renewals; it is clamped to half the lease TTL.
	l3 := ratelimit.New(nil, nil, ratelimit.Config{LeaseTTL: 10 * time.Second})
	if hb := l3.Config().HeartbeatInterval; hb <= 0 || hb >= 10*time.Second {
		t.Errorf("HeartbeatInterval = %v, want (0, 10s)", hb)
	}

	// A slice duration longer than the window would produce zero slices.
	l4 := ratelimit.New(nil, nil, ratelimit.Config{Window: time.Second, SliceDuration: 5 * time.Second})
	if sd := l4.Config().SliceDuration; sd != time.Second {
		t.Errorf("SliceDuration = %v, want clamped to window 1s", sd)
	}
}

func TestReserveTokens(t *testing.T) {
	t.Parallel()

	est := estimator.New()
	est.Register("test-", estimator.WordTokenizer{})
	input := []byte("hello world foo") // WordTokenizer: 3 tokens

	cases := []struct {
		name            string
		model           string
		input           []byte
		maxCompletion   int
		defaultOutput   int
		wantReservation int
	}{
		// 3 (input) + min(100, 500) = 103
		{"explicit max_completion below default", "test-model", input, 100, 500, 103},
		// 3 (input) + model default output limit
		{"unspecified max_completion uses model default", "test-model", input, 0, 500, 503},
		// 3 (input) + min(900, 500) = 503 (capped at model default)
		{"max_completion above model default is capped", "test-model", input, 900, 500, 503},
		// Unknown family falls back to bytes/4: ceil(9/4)=3; 3 + 500
		{"fallback estimator bytes over 4", "claude-3", []byte("123456789"), 0, 500, 503},
		// Negative tokens clamp to zero.
		{"negative max completion clamped", "test-model", nil, -5, 500, 500},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ratelimit.ReserveTokens(est, tc.model, tc.input, tc.maxCompletion, tc.defaultOutput)
			if got != tc.wantReservation {
				t.Fatalf("ReserveTokens = %d, want %d", got, tc.wantReservation)
			}
		})
	}
}
