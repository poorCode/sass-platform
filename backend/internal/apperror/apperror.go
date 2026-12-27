// Package apperror defines the platform error type and the unified JSON error
// envelope shared by /v1, /console/api and /ops/api
// (docs/api/v1-contract.md §5, docs/api/console-api.md §5,
// docs/architecture/ops-console.md §4.3):
//
//	{"error":{"message","type","param","code","request_id"}}
//
// Handler maps errors for go-zero httpx.SetErrorHandlerCtx: known platform
// errors keep their public message/status/type; any other error is logged with
// request context and returned as a generic 500 internal_error without leaking
// internal detail.
package apperror

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/poorCode/sass-platform/backend/internal/obslog"
	"github.com/poorCode/sass-platform/backend/internal/redact"
	"github.com/poorCode/sass-platform/backend/internal/reqid"
	"github.com/zeromicro/go-zero/core/logc"
)

// Error is a platform error with its public HTTP mapping.
type Error struct {
	// Status is the HTTP status code.
	Status int
	// Type is the OpenAI-style error type (e.g. invalid_request_error).
	Type string
	// Code is the platform error code (e.g. validation_failed).
	Code string
	// Message is the human-readable message safe to return to clients.
	Message string
	// Param optionally names the offending request field.
	Param *string
	// RetryAfter is the Retry-After header value in seconds (0 = no header),
	// currently used for 429 too_many_attempts (docs/api/console-api.md §5).
	RetryAfter int
	// Headers are additional response headers attached to the error (e.g. the
	// /v1 x-ratelimit-*, retry-after-ms and x-should-retry headers of a 429;
	// docs/api/v1-contract.md §6). They are written by Write; the Retry-After
	// header always comes from RetryAfter and Content-Type is never overridden.
	Headers map[string]string
}

// Error implements the error interface.
func (e *Error) Error() string { return e.Message }

// Spec describes a code's public mapping (status, type and default message).
type Spec struct {
	Status  int
	Type    string
	Message string
}

// catalog is the single source of truth for code -> status/type/message across
// the /v1, /console/api and /ops/api error tables. Messages are the default
// English developer-facing text; callers may override non-5xx messages via New.
var catalog = map[string]Spec{
	// ---- /v1 contract (docs/api/v1-contract.md §5.2) ----
	"invalid_request":            {400, "invalid_request_error", "The request is invalid."},
	"context_length_exceeded":    {400, "invalid_request_error", "The input exceeds the model context window."},
	"unsupported_parameter":      {400, "invalid_request_error", "The upstream does not support this parameter."},
	"missing_api_key":            {401, "authentication_error", "Missing or malformed Authorization header."},
	"invalid_api_key":            {401, "authentication_error", "Invalid API key."},
	"api_key_disabled":           {401, "authentication_error", "This API key is disabled."},
	"api_key_revoked":            {401, "authentication_error", "This API key has been revoked."},
	"api_key_expired":            {401, "authentication_error", "This API key has expired."},
	"project_archived":           {409, "invalid_request_error", "This project is archived."},
	"organization_suspended":     {403, "permission_error", "This organization is suspended."},
	"model_not_allowed":          {403, "permission_error", "This model is not allowed."},
	"model_not_found":            {404, "not_found_error", "The model does not exist or is not enabled."},
	"not_found":                  {404, "not_found_error", "Not found."},
	"method_not_allowed":         {405, "invalid_request_error", "Method not allowed."},
	"conflict":                   {409, "invalid_request_error", "A conflicting resource already exists."},
	"request_too_large":          {413, "invalid_request_error", "The request body is too large."},
	"rate_limit_exceeded":        {429, "rate_limit_error", "Rate limit exceeded."},
	"concurrency_limit_exceeded": {429, "rate_limit_error", "Concurrency limit exceeded."},
	"quota_exceeded":             {429, "rate_limit_error", "Monthly token quota exceeded."},
	"internal_error":             {500, "server_error", "Internal server error."},
	"upstream_error":             {502, "upstream_error", "The upstream returned an invalid response."},
	"service_unavailable":        {503, "service_unavailable_error", "Service temporarily unavailable."},
	"upstream_timeout":           {504, "upstream_timeout", "The upstream timed out."},

	// ---- /console/api contract (docs/api/console-api.md §5) ----
	"validation_failed":    {400, "invalid_request_error", "Request validation failed."},
	"unauthenticated":      {401, "authentication_error", "Not authenticated or the session has expired."},
	"invalid_credentials":  {401, "authentication_error", "Invalid email or password."},
	"forbidden":            {403, "permission_error", "You do not have permission to perform this action."},
	"csrf_failed":          {403, "permission_error", "CSRF validation failed."},
	"last_owner":           {409, "invalid_request_error", "Cannot demote or remove the last active owner."},
	"invite_expired":       {409, "invalid_request_error", "The invitation has expired or was revoked."},
	"idempotency_conflict": {409, "invalid_request_error", "The idempotency key was reused with a different body."},
	"too_many_attempts":    {429, "rate_limit_error", "Too many failed attempts. Try again later."},

	// ---- /ops/api contract (docs/architecture/ops-console.md §4.3) ----
	"invalid_state_transition": {409, "invalid_request_error", "The state transition is not allowed."},
	"retire_too_early":         {409, "invalid_request_error", "A retired model needs the required notice period."},
}

// New returns a platform error for the given code. Unknown codes are treated as
// internal server errors so a typo can never leak as a 2xx or an unintended 4xx,
// and the caller's message is dropped: an internal error never echoes internal
// detail to clients (it is logged instead).
func New(code, message string) *Error {
	spec, ok := catalog[code]
	if !ok {
		spec = catalog["internal_error"]
		return &Error{Status: spec.Status, Type: spec.Type, Code: "internal_error", Message: spec.Message}
	}
	if message == "" || spec.Status >= 500 {
		// 5xx messages are always the generic catalog text; internal detail
		// must not reach clients.
		message = spec.Message
	}
	return &Error{Status: spec.Status, Type: spec.Type, Code: code, Message: message}
}

// v1Overrides lists codes whose /v1 data-plane mapping differs from the
// control-plane default (docs/api/console-api.md §7: a write on an archived
// project is 409 project_archived on the control plane, 403 permission_error
// on the data plane).
var v1Overrides = map[string]Spec{
	"project_archived": {403, "permission_error", "This project is archived."},
}

// NewV1 returns a data-plane (/v1) error for code. It behaves like New except
// for codes whose /v1 mapping differs (e.g. project_archived is 403 there).
func NewV1(code, message string) *Error {
	e := New(code, message)
	if spec, ok := v1Overrides[code]; ok {
		e.Status = spec.Status
		e.Type = spec.Type
		if message == "" {
			e.Message = spec.Message
		}
	}
	return e
}

// WithParam attaches the offending request field to the error and returns it.
func (e *Error) WithParam(param string) *Error {
	e.Param = &param
	return e
}

// ValidationFailed returns a 400 validation_failed error naming the field.
func ValidationFailed(param, message string) *Error {
	return New("validation_failed", message).WithParam(param)
}

// InvalidRequest returns a 400 invalid_request error.
func InvalidRequest(message string) *Error { return New("invalid_request", message) }

// Unauthenticated returns a 401 unauthenticated error.
func Unauthenticated() *Error { return New("unauthenticated", "") }

// InvalidCredentials returns the uniform 401 invalid_credentials error.
func InvalidCredentials() *Error { return New("invalid_credentials", "") }

// Forbidden returns a 403 forbidden error.
func Forbidden() *Error { return New("forbidden", "") }

// CSRFFailed returns a 403 csrf_failed error.
func CSRFFailed() *Error { return New("csrf_failed", "") }

// OrganizationSuspended returns a 403 organization_suspended error.
func OrganizationSuspended() *Error { return New("organization_suspended", "") }

// NotFound returns a 404 not_found error.
func NotFound() *Error { return New("not_found", "") }

// Conflict returns a 409 conflict error.
func Conflict(message string) *Error { return New("conflict", message) }

// TooManyAttempts returns a 429 too_many_attempts error.
func TooManyAttempts() *Error { return New("too_many_attempts", "") }

// TooManyAttemptsWithRetry returns a 429 too_many_attempts error carrying the
// Retry-After header value (seconds, minimum 1).
func TooManyAttemptsWithRetry(seconds int) *Error {
	if seconds < 1 {
		seconds = 1
	}
	e := New("too_many_attempts", "")
	e.RetryAfter = seconds
	return e
}

// Write writes err to w in the unified envelope using Handler's mapping and
// sets any error-carried headers (Retry-After and Headers). It is for
// middleware that runs outside go-zero's httpx error path and for handlers
// that need error-carried headers (httpx's error handler signature cannot set
// headers).
func Write(w http.ResponseWriter, r *http.Request, err error) {
	status, body := Handler(r.Context(), err)
	var appErr *Error
	if errors.As(err, &appErr) && appErr != nil {
		for k, v := range appErr.Headers {
			if strings.EqualFold(k, "Content-Type") || strings.EqualFold(k, "Retry-After") {
				continue
			}
			w.Header().Set(k, v)
		}
		if appErr.RetryAfter > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(appErr.RetryAfter))
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// ParseError maps a request-parsing/validation error (from go-zero httpx.Parse
// or the validator) to the platform envelope: field-not-set and type-mismatch
// messages become 400 validation_failed naming the field; anything else
// becomes 400 invalid_request. An existing *Error is returned unchanged.
func ParseError(err error) *Error {
	if err == nil {
		return nil
	}
	var appErr *Error
	if errors.As(err, &appErr) && appErr != nil {
		return appErr
	}
	msg := err.Error()
	// encoding/json unmarshal type errors look like:
	//   json: cannot unmarshal number 1.5 into Go struct field CreateModelReq.pt_multiplier_micro of type int64
	//   json: cannot unmarshal string into Go value of type int64  (no field)
	if field := jsonUnmarshalField(msg); field != "" {
		return ValidationFailed(field, field+" has an invalid type")
	}
	// go-zero mapping errors look like:
	//   field "password" is not set
	//   field "name" is not fully set
	//   type mismatch for field "email", expect "string", actual "number"
	const fieldPrefix = `field "`
	if i := strings.Index(msg, fieldPrefix); i >= 0 {
		rest := msg[i+len(fieldPrefix):]
		if j := strings.IndexByte(rest, '"'); j > 0 {
			field := rest[:j]
			if strings.Contains(msg, "type mismatch") {
				return ValidationFailed(field, field+" has an invalid type")
			}
			if strings.Contains(msg, "is not set") || strings.Contains(msg, "is not fully set") || strings.Contains(msg, "mustn't be nil") {
				return ValidationFailed(field, field+" is required")
			}
			return ValidationFailed(field, field+" is invalid")
		}
	}
	return InvalidRequest("The request body is malformed.")
}

// jsonUnmarshalField extracts the JSON field name from an encoding/json
// type-mismatch error such as
//
//	json: cannot unmarshal number 1.5 into Go struct field CreateModelReq.pt_multiplier_micro of type int64
//
// It returns the segment after the last "." before " of type" (the JSON field
// name), or "" when the error carries no struct field (e.g. "... into Go value
// of type int64") or is not an unmarshal type error.
func jsonUnmarshalField(msg string) string {
	const marker = "json: cannot unmarshal "
	if !strings.Contains(msg, marker) {
		return ""
	}
	const fieldMarker = " into Go struct field "
	i := strings.Index(msg, fieldMarker)
	if i < 0 {
		return ""
	}
	rest := msg[i+len(fieldMarker):]
	const typeMarker = " of type "
	j := strings.Index(rest, typeMarker)
	if j <= 0 {
		return ""
	}
	path := rest[:j]
	if k := strings.LastIndexByte(path, '.'); k >= 0 {
		path = path[k+1:]
	}
	// Drop any array/slice index suffix (e.g. modalities[0]).
	if k := strings.IndexByte(path, '['); k >= 0 {
		path = path[:k]
	}
	return strings.TrimSpace(path)
}

// response is the wire shape of the error envelope.
type response struct {
	Error body `json:"error"`
}

type body struct {
	Message   string  `json:"message"`
	Type      string  `json:"type"`
	Param     *string `json:"param"`
	Code      string  `json:"code"`
	RequestID *string `json:"request_id"`
}

// Handler is the go-zero httpx error handler (register with
// httpx.SetErrorHandlerCtx(apperror.Handler)). Known *Error values keep their
// mapping; everything else is logged with request context and returned as a
// generic 500 internal_error.
func Handler(ctx context.Context, err error) (int, any) {
	var appErr *Error
	if !errors.As(err, &appErr) || appErr == nil {
		obslog.SetErrorCode(ctx, "internal_error")
		logc.Errorw(ctx, "unhandled error", logc.Field("error", redactError(err)))
		return http.StatusInternalServerError, envelope(ctx, New("internal_error", ""))
	}

	if appErr.Status >= 500 {
		logc.Errorw(ctx, "platform error", logc.Field("error", redactError(err)))
	}
	if appErr.Status < 400 || appErr.Status > 599 {
		obslog.SetErrorCode(ctx, "internal_error")
		logc.Errorw(ctx, "invalid apperror status, using 500", logc.Field("error", redactError(err)))
		return http.StatusInternalServerError, envelope(ctx, New("internal_error", ""))
	}
	obslog.SetErrorCode(ctx, appErr.Code)
	return appErr.Status, envelope(ctx, appErr)
}

// redactError scrubs credentials (API keys, Bearer tokens, cookies, passwords,
// invite/reset tokens) out of an error string before it is written to the
// structured log (docs/operations/observability.md §2).
func redactError(err error) string {
	if err == nil {
		return ""
	}
	return redact.Scrub(err.Error())
}

func envelope(ctx context.Context, e *Error) response {
	var rid *string
	if id := reqid.FromContext(ctx); id != "" {
		rid = &id
	}
	return response{Error: body{
		Message:   e.Message,
		Type:      e.Type,
		Param:     e.Param,
		Code:      e.Code,
		RequestID: rid,
	}}
}
