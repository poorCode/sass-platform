// Package clienterrors implements POST /console/api/client-errors
// (docs/operations/audit-and-privacy.md §4.3, T-AUD-11, T-OBS-04 partial).
//
// The endpoint is unauthenticated and accepts only the whitelisted fields
// {route, message ≤ 1KB, stack ≤ 8KB, request_id?, user_agent ≤ 512}; extra
// keys are ignored, `route` must be a relative in-app path (absolute URLs are
// rejected), every logged field is passed through redact.Scrub, the per-IP
// rate limit is a fixed Redis window, and nothing is written to the database
// (no PII, no IP stored). Reports fail silently from the client's point of
// view: the endpoint clears per-IP limits with 429 too_many_attempts, and any
// internal logging failure still answers 200 {"status":"ok"}.
package clienterrors

import (
	"context"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/redact"
	"github.com/zeromicro/go-zero/core/logx"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// Size caps (bytes) from audit-and-privacy.md §4.3.
const (
	MaxMessageBytes   = 1024 // 1KB
	MaxStackBytes     = 8192 // 8KB
	MaxUserAgentBytes = 512
	MaxRouteBytes     = 512
	MaxRequestIDBytes = 128
)

// Report is a validated client-error report (whitelisted fields only).
type Report struct {
	Route     string
	Message   string
	Stack     string
	RequestID string
	UserAgent string
}

// Service validates, rate-limits and logs client-error reports.
type Service struct {
	rds *redis.Redis
	// Log is the structured logger sink (injectable in tests; defaults to
	// go-zero's logx Errorw with the request context).
	Log func(ctx context.Context, fields map[string]any)
	// RateLimit is the per-IP report limit per window (default 30).
	RateLimit int
	// WindowSeconds is the fixed window length (default 60).
	WindowSeconds int
	// OnAccepted, when set, is called after a report is accepted (the
	// console_client_errors_total Prometheus counter, observability.md §3.4).
	OnAccepted func()

	count atomic.Int64
}

// NewService creates the client-errors Service backed by rds (may be nil:
// rate limiting is then skipped, fail-open). rds must be non-nil in
// production.
func NewService(rds *redis.Redis) *Service {
	return &Service{
		rds:           rds,
		Log:           logReport,
		RateLimit:     30,
		WindowSeconds: 60,
	}
}

func logReport(ctx context.Context, fields map[string]any) {
	log := logx.WithContext(ctx)
	lf := make([]logx.LogField, 0, len(fields))
	for k, v := range fields {
		lf = append(lf, logx.Field(k, v))
	}
	log.Errorw("client_error", lf...)
}

// Validate checks a raw report against the whitelist and size caps. Failure
// is 400 validation_failed with the offending param.
func Validate(route, message, stack, requestID, userAgent string) (Report, error) {
	r := strings.TrimSpace(route)
	if r == "" {
		return Report{}, apperror.ValidationFailed("route", "route is required")
	}
	if len(r) > MaxRouteBytes {
		return Report{}, apperror.ValidationFailed("route", "route is too long")
	}
	// Only relative in-app paths are accepted: no scheme/host, no
	// protocol-relative URLs, no CR/LF or spaces (audit-and-privacy §4.3).
	if !strings.HasPrefix(r, "/") || strings.HasPrefix(r, "//") || strings.ContainsAny(r, " \t\r\n") ||
		strings.Contains(r, "://") || strings.Contains(r, "\\") {
		return Report{}, apperror.ValidationFailed("route", "route must be a relative path starting with /")
	}
	if strings.TrimSpace(message) == "" {
		return Report{}, apperror.ValidationFailed("message", "message is required")
	}
	if len(message) > MaxMessageBytes {
		return Report{}, apperror.ValidationFailed("message", "message must be at most 1024 bytes")
	}
	if len(stack) > MaxStackBytes {
		return Report{}, apperror.ValidationFailed("stack", "stack must be at most 8192 bytes")
	}
	if len(requestID) > MaxRequestIDBytes {
		return Report{}, apperror.ValidationFailed("request_id", "request_id is too long")
	}
	if len(userAgent) > MaxUserAgentBytes {
		userAgent = truncateUTF8(userAgent, MaxUserAgentBytes)
	}
	return Report{Route: r, Message: message, Stack: stack, RequestID: requestID, UserAgent: userAgent}, nil
}

func truncateUTF8(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// Submit validates and logs one report. ip is used only for rate limiting and
// is never logged or stored. The returned bool reports whether the report was
// accepted (false when rate-limited).
func (s *Service) Submit(ctx context.Context, ip string, in Report) (bool, error) {
	r, err := Validate(in.Route, in.Message, in.Stack, in.RequestID, in.UserAgent)
	if err != nil {
		return false, err
	}
	if s.rateLimited(ctx, ip) {
		return false, apperror.TooManyAttemptsWithRetry(s.WindowSeconds)
	}
	// Scrub every logged string before logging (never log the IP).
	fields := map[string]any{
		"route":   redact.Scrub(r.Route),
		"message": redact.Scrub(r.Message),
	}
	if r.Stack != "" {
		fields["stack"] = redact.Scrub(r.Stack)
	}
	if r.RequestID != "" {
		fields["client_request_id"] = redact.Scrub(r.RequestID)
	}
	if r.UserAgent != "" {
		fields["user_agent"] = redact.Scrub(r.UserAgent)
	}
	if s.Log != nil {
		s.Log(ctx, fields)
	}
	s.count.Add(1)
	if s.OnAccepted != nil {
		s.OnAccepted()
	}
	return true, nil
}

// rateLimited applies the fixed-window per-IP limit. Redis errors fail open
// (the report is still accepted and logged).
func (s *Service) rateLimited(ctx context.Context, ip string) bool {
	if s.rds == nil || ip == "" {
		return false
	}
	key := "ratelimit:client-errors:ip:" + ip
	n, err := s.rds.IncrCtx(ctx, key)
	if err != nil {
		return false
	}
	if n == 1 {
		window := s.WindowSeconds
		if window < 1 {
			window = 1
		}
		_ = s.rds.ExpireCtx(ctx, key, window)
	}
	limit := s.RateLimit
	if limit <= 0 {
		limit = 30
	}
	return n > int64(limit)
}

// ReportCount returns the process-wide accepted report counter (exposed for
// the metrics seam; IMP-17 wires the Prometheus collector).
func (s *Service) ReportCount() int64 {
	return s.count.Load()
}
