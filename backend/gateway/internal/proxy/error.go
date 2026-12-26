// Package proxy implements the gateway's upstream Router forwarding for
// non-streaming calls (docs/architecture/data-plane-gateway.md §3, §10):
// request body minimal rewrite (model → router_model_id), header rewrite
// (Authorization → internal service token, x-request-id, traceparent),
// round-robin endpoint selection, error mapping of upstream statuses into the
// /v1 platform error envelope, and non-stream usage validation/backfill.
package proxy

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/poorCode/sass-platform/backend/internal/apperror"
)

// platform400Codes are the v1-contract §5.2 400 codes that an upstream 400
// error may carry through (data-plane-gateway §10): preserving the code lets
// clients distinguish context_length_exceeded and unsupported_parameter.
var platform400Codes = map[string]bool{
	"invalid_request":         true,
	"context_length_exceeded": true,
	"unsupported_parameter":   true,
}

// upstreamError is the OpenAI-style error object inside an upstream error
// response body.
type upstreamError struct {
	Error struct {
		Message string  `json:"message"`
		Type    string  `json:"type"`
		Param   *string `json:"param"`
		Code    any     `json:"code"`
	} `json:"error"`
}

// MapUpstreamStatus maps a non-2xx upstream Router response to the platform
// /v1 error (data-plane-gateway §10):
//
//	400 + known platform code → preserve code (400 invalid_request_error)
//	400 otherwise             → 400 invalid_request
//	401/403/404/500/502       → 502 upstream_error
//	429                       → 503 service_unavailable + x-should-retry: true + Retry-After passthrough (default 1s)
//	503                       → 503 service_unavailable + x-should-retry: true
//	504                       → 504 upstream_timeout
//
// The upstream message is never echoed (only platform text); the upstream
// param is preserved when present. retryAfter is the upstream Retry-After
// header value ("" when absent).
func MapUpstreamStatus(status int, body []byte, retryAfter string) *apperror.Error {
	var ue upstreamError
	_ = json.Unmarshal(body, &ue)
	var codes []string
	if s, ok := ue.Error.Code.(string); ok && s != "" {
		codes = append(codes, s)
		if s == "context_length_exceeded" || s == "unsupported_parameter" {
			// Preserve the known platform 400 code.
			e := apperror.NewV1(s, "")
			if ue.Error.Param != nil {
				e.Param = ue.Error.Param
			}
			e.Headers = map[string]string{"x-should-retry": "false"}
			return e
		}
	}
	_ = codes

	switch status {
	case 400:
		e := apperror.NewV1("invalid_request", "")
		if ue.Error.Param != nil {
			e.Param = ue.Error.Param
		}
		// All 4xx except 408/409/429 are non-retryable (v1-contract §6).
		e.Headers = map[string]string{"x-should-retry": "false"}
		return e
	case 401, 403, 404, 500, 502:
		return apperror.NewV1("upstream_error", "")
	case 429:
		e := apperror.NewV1("service_unavailable", "")
		ra := parseRetryAfter(retryAfter)
		e.RetryAfter = ra
		e.Headers = map[string]string{
			"x-should-retry": "true",
			"Retry-After":    strconv.Itoa(ra),
			"retry-after-ms": strconv.Itoa(ra * 1000),
		}
		return e
	case 503:
		e := apperror.NewV1("service_unavailable", "")
		e.Headers = map[string]string{"x-should-retry": "true"}
		return e
	case 504:
		return apperror.NewV1("upstream_timeout", "")
	default:
		return apperror.NewV1("upstream_error", "")
	}
}

// parseRetryAfter parses the upstream Retry-After (seconds, integer >= 1);
// absent/invalid yields the documented default 1s.
func parseRetryAfter(v string) int {
	v = strings.TrimSpace(v)
	if v == "" {
		return 1
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return 1
	}
	return n
}

// MapStreamErrorFrame maps an upstream Router mid-stream error frame
// ({"error":{...}}) to the platform /v1 error (data-plane-gateway §4, §10):
// known platform 400 codes are preserved, timeout-shaped errors become
// upstream_timeout, everything else becomes upstream_error. The upstream
// message is never echoed; the upstream param is preserved when present.
func MapStreamErrorFrame(body []byte) *apperror.Error {
	var ue upstreamError
	_ = json.Unmarshal(body, &ue)
	code := ""
	if s, ok := ue.Error.Code.(string); ok {
		code = s
	}
	var e *apperror.Error
	switch {
	case code == "context_length_exceeded" || code == "unsupported_parameter":
		e = apperror.NewV1(code, "")
	case code == "upstream_timeout" || ue.Error.Type == "upstream_timeout" || ue.Error.Type == "timeout":
		e = apperror.NewV1("upstream_timeout", "")
	default:
		e = apperror.NewV1("upstream_error", "")
	}
	if ue.Error.Param != nil {
		e.Param = ue.Error.Param
	}
	return e
}
