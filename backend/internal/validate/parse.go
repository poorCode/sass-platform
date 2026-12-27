package validate

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"

	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/zeromicro/go-zero/rest/httpx"
)

// Parse parses a request the go-zero way (httpx.Parse: path/form/header/JSON
// decoding plus the go-playground/validator tags wired by New) and maps any
// failure through apperror.ParseError so handlers return the documented 400
// envelope (validation_failed with param, or invalid_request for malformed
// JSON).
//
// go-zero's JSON mapping decodes numbers as json.Number and reports an
// integer syntax/range failure without the field name (e.g. 12.5 into an
// int64 field yields `strconv.ParseInt: parsing "12.5": invalid syntax`), so
// it cannot name the parameter. encoding/json does name the struct field in
// its UnmarshalTypeError (`json: cannot unmarshal number 12.5 into Go struct
// field CreateModelReq.pt_multiplier_micro of type int64`); Parse therefore
// pre-checks the JSON value types with encoding/json and returns
// validation_failed param <field> for type mismatches before handing the
// request to httpx.Parse. Malformed JSON and every other failure still go
// through httpx.Parse / apperror.ParseError.
func Parse(r *http.Request, req any) error {
	if err := checkJSONTypes(r, req); err != nil {
		return err
	}
	if err := httpx.Parse(r, req); err != nil {
		return apperror.ParseError(err)
	}
	return nil
}

// checkJSONTypes decodes the JSON body into a fresh zero value of req's type
// with encoding/json to surface type mismatches with their field name. Other
// errors (malformed JSON, non-object bodies) are ignored so httpx.Parse
// reports them as invalid_request.
func checkJSONTypes(r *http.Request, req any) error {
	if r == nil || r.Body == nil || r.Body == http.NoBody || r.ContentLength <= 0 {
		return nil
	}
	if !strings.Contains(r.Header.Get("Content-Type"), "application/json") {
		return nil
	}
	const maxPrecheckBytes = 1 << 20
	orig := r.Body
	raw, err := io.ReadAll(io.LimitReader(orig, maxPrecheckBytes))
	if err != nil {
		r.Body = io.NopCloser(bytes.NewReader(raw))
		return apperror.InvalidRequest("The request body is malformed.")
	}
	// Restore the body for httpx.Parse (and for callers that re-read it). If
	// the body exceeds the pre-check budget, stream the remainder untouched
	// so httpx.Parse still sees the complete payload (up to its own limit).
	if len(raw) == maxPrecheckBytes {
		r.Body = struct {
			io.Reader
			io.Closer
		}{Reader: io.MultiReader(bytes.NewReader(raw), orig), Closer: orig}
	} else {
		r.Body = io.NopCloser(bytes.NewReader(raw))
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	target := newLike(req)
	if target == nil {
		return nil
	}
	if err := json.Unmarshal(raw, target); err != nil {
		var ute *json.UnmarshalTypeError
		if errors.As(err, &ute) && ute.Field != "" {
			return apperror.ParseError(err)
		}
	}
	return nil
}

// newLike allocates a fresh zero value of the same type as req (which must be
// a non-nil pointer) so the pre-check never mutates the request being parsed.
func newLike(req any) any {
	if req == nil {
		return nil
	}
	t := reflect.TypeOf(req)
	if t.Kind() != reflect.Ptr {
		return nil
	}
	return reflect.New(t.Elem()).Interface()
}
