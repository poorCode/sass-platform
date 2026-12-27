package apperror_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/errorcatalog"
	"github.com/poorCode/sass-platform/backend/internal/obslog"
	"github.com/poorCode/sass-platform/backend/internal/reqid"
)

// envelope mirrors the contract JSON shape (v1-contract §5.1):
// {"error":{"message","type","param","code","request_id"}}.
type envelope struct {
	Error struct {
		Message   string  `json:"message"`
		Type      string  `json:"type"`
		Param     *string `json:"param"`
		Code      string  `json:"code"`
		RequestID string  `json:"request_id"`
	} `json:"error"`
}

func decode(t *testing.T, body any) envelope {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}
	var e envelope
	if err := json.Unmarshal(b, &e); err != nil {
		t.Fatalf("unmarshal envelope %s: %v", b, err)
	}
	// The envelope must always emit param and request_id keys, even when null.
	var raw map[string]map[string]any
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"message", "type", "param", "code", "request_id"} {
		if _, ok := raw["error"][key]; !ok {
			t.Fatalf("envelope missing key %q: %s", key, b)
		}
	}
	return e
}

func TestHandler_MapsKnownCodesToStatusTypeAndMessage(t *testing.T) {
	t.Parallel()
	ctx := reqid.WithContext(context.Background(), "req_test")

	cases := []struct {
		name       string
		err        *apperror.Error
		wantStatus int
		wantType   string
		wantCode   string
		wantParam  string
	}{
		{"invalid_request", apperror.InvalidRequest("bad json"), 400, "invalid_request_error", "invalid_request", ""},
		{"validation_failed", apperror.ValidationFailed("email", "must be a valid email"), 400, "invalid_request_error", "validation_failed", "email"},
		{"unauthenticated", apperror.Unauthenticated(), 401, "authentication_error", "unauthenticated", ""},
		{"invalid_credentials", apperror.InvalidCredentials(), 401, "authentication_error", "invalid_credentials", ""},
		{"forbidden", apperror.Forbidden(), 403, "permission_error", "forbidden", ""},
		{"csrf_failed", apperror.CSRFFailed(), 403, "permission_error", "csrf_failed", ""},
		{"organization_suspended", apperror.OrganizationSuspended(), 403, "permission_error", "organization_suspended", ""},
		{"not_found", apperror.NotFound(), 404, "not_found_error", "not_found", ""},
		{"conflict", apperror.Conflict("project name exists"), 409, "invalid_request_error", "conflict", ""},
		{"last_owner", apperror.New("last_owner", "cannot remove the last owner"), 409, "invalid_request_error", "last_owner", ""},
		{"project_archived_control", apperror.New("project_archived", "project is archived"), 409, "invalid_request_error", "project_archived", ""},
		{"project_archived_v1", apperror.NewV1("project_archived", "project is archived"), 403, "permission_error", "project_archived", ""},
		{"invite_expired", apperror.New("invite_expired", "invitation is expired"), 409, "invalid_request_error", "invite_expired", ""},
		{"idempotency_conflict", apperror.New("idempotency_conflict", "idempotency key reused with a different body"), 409, "invalid_request_error", "idempotency_conflict", ""},
		{"too_many_attempts", apperror.TooManyAttempts(), 429, "rate_limit_error", "too_many_attempts", ""},
		// v1 data-plane codes
		{"context_length_exceeded", apperror.New("context_length_exceeded", "too long"), 400, "invalid_request_error", "context_length_exceeded", ""},
		{"unsupported_parameter", apperror.New("unsupported_parameter", "nope"), 400, "invalid_request_error", "unsupported_parameter", ""},
		{"missing_api_key", apperror.New("missing_api_key", "missing"), 401, "authentication_error", "missing_api_key", ""},
		{"invalid_api_key", apperror.New("invalid_api_key", "unknown"), 401, "authentication_error", "invalid_api_key", ""},
		{"api_key_disabled", apperror.New("api_key_disabled", "disabled"), 401, "authentication_error", "api_key_disabled", ""},
		{"api_key_revoked", apperror.New("api_key_revoked", "revoked"), 401, "authentication_error", "api_key_revoked", ""},
		{"api_key_expired", apperror.New("api_key_expired", "expired"), 401, "authentication_error", "api_key_expired", ""},
		{"model_not_allowed", apperror.New("model_not_allowed", "not allowed"), 403, "permission_error", "model_not_allowed", ""},
		{"model_not_found", apperror.New("model_not_found", "unknown model"), 404, "not_found_error", "model_not_found", ""},
		{"method_not_allowed", apperror.New("method_not_allowed", "wrong method"), 405, "invalid_request_error", "method_not_allowed", ""},
		{"request_too_large", apperror.New("request_too_large", "too large"), 413, "invalid_request_error", "request_too_large", ""},
		{"rate_limit_exceeded", apperror.New("rate_limit_exceeded", "slow down"), 429, "rate_limit_error", "rate_limit_exceeded", ""},
		{"concurrency_limit_exceeded", apperror.New("concurrency_limit_exceeded", "too many"), 429, "rate_limit_error", "concurrency_limit_exceeded", ""},
		{"quota_exceeded", apperror.New("quota_exceeded", "out of quota"), 429, "rate_limit_error", "quota_exceeded", ""},
		{"upstream_error", apperror.New("upstream_error", "bad upstream"), 502, "upstream_error", "upstream_error", ""},
		{"service_unavailable", apperror.New("service_unavailable", "unavailable"), 503, "service_unavailable_error", "service_unavailable", ""},
		{"upstream_timeout", apperror.New("upstream_timeout", "timeout"), 504, "upstream_timeout", "upstream_timeout", ""},
		// ops codes
		{"invalid_state_transition", apperror.New("invalid_state_transition", "no"), 409, "invalid_request_error", "invalid_state_transition", ""},
		{"retire_too_early", apperror.New("retire_too_early", "too early"), 409, "invalid_request_error", "retire_too_early", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, body := apperror.Handler(ctx, tc.err)
			if status != tc.wantStatus {
				t.Fatalf("status = %d, want %d", status, tc.wantStatus)
			}
			e := decode(t, body)
			if e.Error.Type != tc.wantType {
				t.Errorf("type = %q, want %q", e.Error.Type, tc.wantType)
			}
			if e.Error.Code != tc.wantCode {
				t.Errorf("code = %q, want %q", e.Error.Code, tc.wantCode)
			}
			if e.Error.RequestID != "req_test" {
				t.Errorf("request_id = %q, want req_test", e.Error.RequestID)
			}
			if tc.wantParam == "" && e.Error.Param != nil {
				t.Errorf("param = %v, want null", *e.Error.Param)
			}
			if tc.wantParam != "" && (e.Error.Param == nil || *e.Error.Param != tc.wantParam) {
				t.Errorf("param = %v, want %q", e.Error.Param, tc.wantParam)
			}
			if e.Error.Message == "" {
				t.Error("message must not be empty")
			}
		})
	}
}

func TestHandler_UnknownErrorBecomesGeneric500(t *testing.T) {
	t.Parallel()
	ctx := reqid.WithContext(context.Background(), "req_x")

	status, body := apperror.Handler(ctx, errors.New("connection reset by peer: secret internal detail"))
	if status != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", status)
	}
	e := decode(t, body)
	if e.Error.Code != "internal_error" || e.Error.Type != "server_error" {
		t.Fatalf("code/type = %q/%q, want internal_error/server_error", e.Error.Code, e.Error.Type)
	}
	if strings.Contains(e.Error.Message, "connection reset") || strings.Contains(e.Error.Message, "secret") {
		t.Fatalf("internal error detail leaked to client: %q", e.Error.Message)
	}
	if e.Error.RequestID != "req_x" {
		t.Fatalf("request_id = %q, want req_x", e.Error.RequestID)
	}
}

func TestHandler_WrappedErrorIsUnwrapped(t *testing.T) {
	t.Parallel()
	ctx := reqid.WithContext(context.Background(), "req_w")
	err := fmt.Errorf("load project: %w", apperror.NotFound())

	status, body := apperror.Handler(ctx, err)
	if status != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", status)
	}
	if e := decode(t, body); e.Error.Code != "not_found" {
		t.Fatalf("code = %q, want not_found", e.Error.Code)
	}
}

func TestHandler_WrappedInternalErrorDoesNotLeak(t *testing.T) {
	t.Parallel()
	ctx := reqid.WithContext(context.Background(), "req_i")
	err := fmt.Errorf("query audit_events: %w", errors.New("password authentication failed for user"))

	status, body := apperror.Handler(ctx, err)
	if status != 500 {
		t.Fatalf("status = %d, want 500", status)
	}
	if strings.Contains(decode(t, body).Error.Message, "password") {
		t.Fatalf("internal error leaked: %v", body)
	}
}

func TestHandler_NilRequestIDStillEmitsFieldAsNull(t *testing.T) {
	t.Parallel()
	status, body := apperror.Handler(context.Background(), apperror.NotFound())
	if status != 404 {
		t.Fatalf("status = %d, want 404", status)
	}
	e := decode(t, body)
	if e.Error.RequestID != "" {
		t.Fatalf("request_id = %q, want empty", e.Error.RequestID)
	}
}

func TestNew_UnknownCodeDefaultsTo500(t *testing.T) {
	t.Parallel()
	// A code not in the contract table must not be mapped to 200 or a 4xx.
	e := apperror.New("not_a_real_code", "x")
	if e.Status != 500 || e.Type != "server_error" {
		t.Fatalf("unknown code => status=%d type=%q, want 500/server_error", e.Status, e.Type)
	}
}

func TestWithParam_ReturnsACopy(t *testing.T) {
	t.Parallel()
	base := apperror.ValidationFailed("email", "bad")
	if base.Param == nil || *base.Param != "email" {
		t.Fatalf("param = %v, want email", base.Param)
	}
	other := apperror.ValidationFailed("name", "bad")
	if other.Param == nil || *other.Param != "name" {
		t.Fatalf("param = %v, want name", other.Param)
	}
	if base.Param == other.Param {
		t.Fatal("ValidationFailed shares the Param pointer between calls")
	}
}

func TestError_ErrorMethodIncludesMessage(t *testing.T) {
	t.Parallel()
	err := apperror.New("conflict", "project name exists")
	if !strings.Contains(err.Error(), "project name exists") {
		t.Fatalf("Error() = %q", err.Error())
	}
	var target *apperror.Error
	if !errors.As(fmt.Errorf("wrap: %w", err), &target) {
		t.Fatal("errors.As failed to find *apperror.Error")
	}
}

func TestNew_UnknownCodeDropsCallerMessage(t *testing.T) {
	t.Parallel()
	e := apperror.New("not_a_real_code", "connection reset: secret detail")
	if e.Code != "internal_error" || e.Status != 500 {
		t.Fatalf("unknown code = %s/%d", e.Code, e.Status)
	}
	if strings.Contains(e.Message, "secret") || strings.Contains(e.Message, "connection reset") {
		t.Fatalf("unknown code leaked caller message: %q", e.Message)
	}
}

func TestNew_ServerErrorsUseGenericMessage(t *testing.T) {
	t.Parallel()
	e := apperror.New("internal_error", "db password authentication failed for user sass")
	if strings.Contains(e.Message, "password") {
		t.Fatalf("5xx leaked internal message: %q", e.Message)
	}
}

// TestV1Catalog_MatchesGeneratedErrorCatalog guards the /v1 code table in
// apperror against drift from docs/api/v1-contract.md §5.2 (the generated
// errorcatalog is the single source of truth for the contract table).
func TestV1Catalog_MatchesGeneratedErrorCatalog(t *testing.T) {
	t.Parallel()
	entries := errorcatalog.All()
	if len(entries) == 0 {
		t.Fatal("errorcatalog.All() is empty")
	}
	for _, e := range entries {
		got := apperror.NewV1(e.Code, "")
		if got.Status != e.Status || got.Type != e.Type {
			t.Errorf("%s: apperror = %d/%s, contract = %d/%s", e.Code, got.Status, got.Type, e.Status, e.Type)
		}
	}
}

func TestWrite_TooManyAttemptsSetsRetryAfterHeader(t *testing.T) {
	t.Parallel()
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/console/api/auth/login", nil)
	r = r.WithContext(reqid.WithContext(r.Context(), "req_retry"))
	err := apperror.TooManyAttemptsWithRetry(12)
	apperror.Write(rec, r, err)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", rec.Code)
	}
	if got := rec.Header().Get("Retry-After"); got != "12" {
		t.Fatalf("Retry-After = %q, want 12", got)
	}
	e := decode(t, json.RawMessage(rec.Body.Bytes()))
	if e.Error.Code != "too_many_attempts" || e.Error.Type != "rate_limit_error" {
		t.Fatalf("envelope = %+v", e)
	}
	if e.Error.RequestID != "req_retry" {
		t.Fatalf("request_id = %q", e.Error.RequestID)
	}
	// Minimum 1 second.
	rec = httptest.NewRecorder()
	apperror.Write(rec, r, apperror.TooManyAttemptsWithRetry(0))
	if got := rec.Header().Get("Retry-After"); got != "1" {
		t.Fatalf("Retry-After(0) = %q, want 1", got)
	}
}

func TestParseError_MapsFieldNotSetToValidationFailed(t *testing.T) {
	t.Parallel()
	cases := []struct {
		err   error
		want  int
		code  string
		param string
	}{
		{errors.New(`field "password" is not set`), 400, "validation_failed", "password"},
		{errors.New(`type mismatch for field "email", expect "string", actual "number"`), 400, "validation_failed", "email"},
		{errors.New("string: `{not json`, error: `invalid character`"), 400, "invalid_request", ""},
		{errors.New("unexpected end of JSON input"), 400, "invalid_request", ""},
		// encoding/json unmarshal type errors carry the struct field name
		// before " of type"; map them to validation_failed with that param.
		{errors.New("json: cannot unmarshal number 1.5 into Go struct field CreateModelReq.pt_multiplier_micro of type int64"), 400, "validation_failed", "pt_multiplier_micro"},
		{errors.New("json: cannot unmarshal string into Go struct field PatchMemberPersonalQuotaReq.monthly_pt_micro of type int64"), 400, "validation_failed", "monthly_pt_micro"},
		{errors.New("json: cannot unmarshal bool into Go struct field CreateQuotaRequestReq.requested_pt_micro of type int64"), 400, "validation_failed", "requested_pt_micro"},
		// Wrapped errors are still recognised.
		{fmt.Errorf("parse body: %w", errors.New("json: cannot unmarshal number 9223372036854775808 into Go struct field CreateModelReq.pt_multiplier_micro of type int64")), 400, "validation_failed", "pt_multiplier_micro"},
		// No struct field (Go value target) or non-unmarshal error falls back
		// to invalid_request without a param.
		{errors.New("json: cannot unmarshal number 1.5 into Go value of type int64"), 400, "invalid_request", ""},
		{errors.New("json: cannot unmarshal string into Go struct field of type int64"), 400, "invalid_request", ""},
		{errors.New(`strconv.ParseInt: parsing "12.5": invalid syntax`), 400, "invalid_request", ""},
	}
	for _, tc := range cases {
		e := apperror.ParseError(tc.err)
		if e.Status != tc.want || e.Code != tc.code {
			t.Errorf("ParseError(%q) = %d/%s, want %d/%s", tc.err, e.Status, e.Code, tc.want, tc.code)
		}
		if tc.param != "" && (e.Param == nil || *e.Param != tc.param) {
			t.Errorf("ParseError(%q) param = %v, want %q", tc.err, e.Param, tc.param)
		}
		if tc.param == "" && e.Param != nil {
			t.Errorf("ParseError(%q) param = %v, want nil", tc.err, *e.Param)
		}
	}
}

func TestParseError_PassesThroughAppError(t *testing.T) {
	t.Parallel()
	in := apperror.ValidationFailed("email", "bad")
	if got := apperror.ParseError(in); got != in {
		t.Fatalf("ParseError(appError) = %p, want same pointer %p", got, in)
	}
}

func TestWrite_SetsExtraHeaders(t *testing.T) {
	t.Parallel()
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	r = r.WithContext(reqid.WithContext(r.Context(), "req_hdr"))
	e := apperror.NewV1("rate_limit_exceeded", "Rate limit exceeded: requests per minute limit is 600")
	e.RetryAfter = 12
	e.Headers = map[string]string{
		"x-ratelimit-limit-requests":     "600",
		"x-ratelimit-remaining-requests": "0",
		"x-ratelimit-reset-requests":     "12s",
		"retry-after-ms":                 "12345",
		"x-should-retry":                 "true",
	}
	apperror.Write(rec, r, e)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", rec.Code)
	}
	want := map[string]string{
		"Retry-After":                    "12",
		"x-ratelimit-limit-requests":     "600",
		"x-ratelimit-remaining-requests": "0",
		"x-ratelimit-reset-requests":     "12s",
		"retry-after-ms":                 "12345",
		"x-should-retry":                 "true",
	}
	for k, v := range want {
		if got := rec.Header().Get(k); got != v {
			t.Errorf("header %s = %q, want %q", k, got, v)
		}
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q", ct)
	}
}

func TestWrite_ErrorHeadersCannotOverrideContentTypeOrRetryAfter(t *testing.T) {
	t.Parallel()
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	e := apperror.NewV1("rate_limit_exceeded", "slow")
	e.RetryAfter = 3
	e.Headers = map[string]string{
		"Content-Type": "text/plain",
		"Retry-After":  "999",
	}
	apperror.Write(rec, r, e)
	if got := rec.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Errorf("Content-Type = %q, want application/json; charset=utf-8", got)
	}
	if got := rec.Header().Get("Retry-After"); got != "3" {
		t.Errorf("Retry-After = %q, want 3 (from Error.RetryAfter)", got)
	}
}

// T-OBS-02: the unified request summary log carries error_code; the apperror
// handler records the platform code into the obslog request state.
func TestHandler_RecordsErrorCodeForSummaryLog(t *testing.T) {
	t.Parallel()
	ctx, _ := obslog.WithFields(reqid.WithContext(context.Background(), "req_obs"))
	status, _ := apperror.Handler(ctx, apperror.NewV1("quota_exceeded", ""))
	if status != http.StatusTooManyRequests {
		t.Fatalf("status = %d", status)
	}
	if got := obslog.FieldsFromContext(ctx).Snapshot()["error_code"]; got != "quota_exceeded" {
		t.Fatalf("error_code = %q, want quota_exceeded", got)
	}

	// Unknown errors map to internal_error and still record the code (the
	// internal detail is logged separately, never in the summary).
	ctx2, _ := obslog.WithFields(context.Background())
	apperror.Handler(ctx2, errors.New("boom"))
	if got := obslog.FieldsFromContext(ctx2).Snapshot()["error_code"]; got != "internal_error" {
		t.Fatalf("unknown error code = %q, want internal_error", got)
	}

	// Write (used by middleware outside the httpx error path) records it too.
	ctx3, _ := obslog.WithFields(context.Background())
	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil).WithContext(ctx3)
	apperror.Write(httptest.NewRecorder(), req, apperror.NotFound())
	if got := obslog.FieldsFromContext(ctx3).Snapshot()["error_code"]; got != "not_found" {
		t.Fatalf("Write error_code = %q, want not_found", got)
	}
}
