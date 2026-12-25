package validate_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/validate"
)

type loginReq struct {
	Email    string `json:"email" validate:"required,email"`
	Password string `json:"password" validate:"required"`
	Count    int    `json:"count" validate:"gte=0"`
}

func TestValidate_MapsFieldErrorsToValidationFailed(t *testing.T) {
	t.Parallel()
	v := validate.New()
	r := httptest.NewRequest(http.MethodPost, "/", nil)

	cases := []struct {
		name      string
		req       loginReq
		wantParam string
	}{
		{"missing email", loginReq{Password: "x"}, "email"},
		{"invalid email", loginReq{Email: "not-an-email", Password: "x"}, "email"},
		{"missing password", loginReq{Email: "a@example.com"}, "password"},
		{"negative count", loginReq{Email: "a@example.com", Password: "x", Count: -1}, "count"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := v.Validate(r, &tc.req)
			if err == nil {
				t.Fatalf("Validate(%+v) = nil, want error", tc.req)
			}
			var appErr *apperror.Error
			if !errors.As(err, &appErr) {
				t.Fatalf("error type = %T, want *apperror.Error", err)
			}
			if appErr.Status != http.StatusBadRequest || appErr.Code != "validation_failed" {
				t.Fatalf("error = %d/%s, want 400 validation_failed", appErr.Status, appErr.Code)
			}
			if appErr.Param == nil || *appErr.Param != tc.wantParam {
				t.Fatalf("param = %v, want %q", appErr.Param, tc.wantParam)
			}
		})
	}
}

func TestValidate_ValidRequestPasses(t *testing.T) {
	t.Parallel()
	v := validate.New()
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	req := loginReq{Email: "a@example.com", Password: "secret-value"}
	if err := v.Validate(r, &req); err != nil {
		t.Fatalf("Validate(valid) = %v, want nil", err)
	}
}

func TestValidate_JSONFieldNamesInParam(t *testing.T) {
	t.Parallel()
	type req struct {
		CurrentPassword string `json:"current_password" validate:"required"`
	}
	v := validate.New()
	err := v.Validate(httptest.NewRequest(http.MethodPost, "/", nil), &req{})
	var appErr *apperror.Error
	if !errors.As(err, &appErr) || appErr.Param == nil || *appErr.Param != "current_password" {
		t.Fatalf("param = %v (err %v), want current_password", appErr, err)
	}
}

func TestValidate_AdditionalTagMessages(t *testing.T) {
	t.Parallel()
	type req struct {
		MinVal string `json:"name" validate:"min=3"`
		MaxVal string `json:"bio" validate:"max=3"`
		GtVal  int    `json:"rpm" validate:"gt=0"`
	}
	v := validate.New()
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	for _, tc := range []struct {
		field string
		in    req
	}{
		{"name", req{MinVal: "ab", MaxVal: "ok", GtVal: 1}},
		{"bio", req{MinVal: "abc", MaxVal: "toolong", GtVal: 1}},
		{"rpm", req{MinVal: "abc", MaxVal: "ok", GtVal: 0}},
	} {
		err := v.Validate(r, &tc.in)
		var appErr *apperror.Error
		if !errors.As(err, &appErr) || appErr.Param == nil || *appErr.Param != tc.field {
			t.Fatalf("field %s: err = %v, param = %v", tc.field, err, appErr)
		}
	}
	// Non-validation error is passed through (pointer to nil invalid data).
	if err := v.Validate(r, "not-a-struct"); err == nil {
		t.Fatal("expected error for non-struct input")
	}
}
