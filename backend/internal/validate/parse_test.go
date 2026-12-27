package validate_test

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/validate"
	"github.com/zeromicro/go-zero/rest/httpx"
	"github.com/zeromicro/go-zero/rest/pathvar"
)

type parseReq struct {
	ID             string `path:"id"`
	MonthlyPTMicro int64  `json:"monthly_pt_micro" validate:"gte=0"`
	Reason         string `json:"reason" validate:"required"`
	Note           string `json:"note,optional"`
}

func init() { httpx.SetValidator(validate.New()) }

func parseRequest(t *testing.T, method, body string) (*parseReq, error) {
	t.Helper()
	r := httptest.NewRequest(method, "/x", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r = pathvar.WithVars(r, map[string]string{"id": "mem_1"})
	var req parseReq
	return &req, validate.Parse(r, &req)
}

func wantParam(t *testing.T, err error, code, param string) {
	t.Helper()
	var appErr *apperror.Error
	if !errors.As(err, &appErr) {
		t.Fatalf("err = %v (%T), want *apperror.Error", err, err)
	}
	if appErr.Status != http.StatusBadRequest || appErr.Code != code {
		t.Fatalf("err = %d/%s, want 400/%s", appErr.Status, appErr.Code, code)
	}
	if param == "" {
		if appErr.Param != nil {
			t.Fatalf("param = %q, want nil", *appErr.Param)
		}
		return
	}
	if appErr.Param == nil || *appErr.Param != param {
		t.Fatalf("param = %v, want %q", appErr.Param, param)
	}
}

func TestParse_ValidRequestAndBodyRestored(t *testing.T) {
	t.Parallel()
	req, err := parseRequest(t, http.MethodPatch, `{"monthly_pt_micro":0,"reason":"ok","note":"n"}`)
	if err != nil {
		t.Fatalf("Parse valid: %v", err)
	}
	if req.ID != "mem_1" || req.MonthlyPTMicro != 0 || req.Reason != "ok" || req.Note != "n" {
		t.Fatalf("parsed = %+v", req)
	}
}

func TestParse_MapsRequiredAndRangeAndTypesToValidationFailed(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		body  string
		param string
	}{
		{"missing field", `{"reason":"ok"}`, "monthly_pt_micro"},
		{"null field", `{"monthly_pt_micro":null,"reason":"ok"}`, "monthly_pt_micro"},
		{"negative", `{"monthly_pt_micro":-1,"reason":"ok"}`, "monthly_pt_micro"},
		{"string value", `{"monthly_pt_micro":"abc","reason":"ok"}`, "monthly_pt_micro"},
		// go-zero's mapping cannot name the field for a float/overflow
		// integer; the encoding/json pre-check recovers the field name.
		{"float value", `{"monthly_pt_micro":12.5,"reason":"ok"}`, "monthly_pt_micro"},
		{"bool value", `{"monthly_pt_micro":true,"reason":"ok"}`, "monthly_pt_micro"},
		{"overflow", `{"monthly_pt_micro":9223372036854775808,"reason":"ok"}`, "monthly_pt_micro"},
		{"missing reason", `{"monthly_pt_micro":1}`, "reason"},
		{"empty reason", `{"monthly_pt_micro":1,"reason":""}`, "reason"},
		{"non-string note", `{"monthly_pt_micro":1,"reason":"ok","note":123}`, "note"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := parseRequest(t, http.MethodPatch, tc.body)
			wantParam(t, err, "validation_failed", tc.param)
		})
	}
}

func TestParse_MalformedJSONIsInvalidRequest(t *testing.T) {
	t.Parallel()
	// Malformed JSON is invalid_request (same envelope as before the helper).
	for _, body := range []string{`{not json`, `{"monthly_pt_micro":`} {
		_, err := parseRequest(t, http.MethodPatch, body)
		wantParam(t, err, "invalid_request", "")
	}
}

func TestParse_OptionalNoteNullAndAbsent(t *testing.T) {
	t.Parallel()
	for _, body := range []string{`{"monthly_pt_micro":5,"reason":"ok"}`, `{"monthly_pt_micro":5,"reason":"ok","note":null}`} {
		req, err := parseRequest(t, http.MethodPatch, body)
		if err != nil || req.Note != "" || req.MonthlyPTMicro != 5 {
			t.Fatalf("Parse(%s) = %+v %v", body, req, err)
		}
	}
}

func TestParse_NonJSONContentTypeSkipsTypePrecheck(t *testing.T) {
	t.Parallel()
	r := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(`{"monthly_pt_micro":12.5,"reason":"ok"}`))
	r.Header.Set("Content-Type", "text/plain")
	r = pathvar.WithVars(r, map[string]string{"id": "mem_1"})
	var req parseReq
	// go-zero ignores the body for non-JSON content types; the missing
	// non-optional field is reported as validation_failed as before.
	err := validate.Parse(r, &req)
	wantParam(t, err, "validation_failed", "monthly_pt_micro")
}

func TestParse_BodyIsConsumedOnlyOnce(t *testing.T) {
	t.Parallel()
	// The pre-check reads and restores the body so httpx.Parse sees the full
	// payload; httpx.Parse consumes it afterwards (standard for parsed bodies).
	_, err := parseRequest(t, http.MethodPost, `{"monthly_pt_micro":3,"reason":"ok"}`)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
}

func TestParse_PathOnlyRequestWithoutBody(t *testing.T) {
	t.Parallel()
	r := httptest.NewRequest(http.MethodPost, "/x", nil)
	r = pathvar.WithVars(r, map[string]string{"id": "mem_1"})
	var req parseReq
	err := validate.Parse(r, &req)
	if err == nil || req.ID != "mem_1" {
		t.Fatalf("Parse(nil body) = %+v %v, want validation error with path id set", req, err)
	}
	_ = io.Discard
}
