// Package validate wires go-playground/validator/v10 into go-zero's request
// parsing (httpx.SetValidator) so `validate:"..."` tags on generated .api
// types are enforced, and maps validation failures to the platform error
// envelope (400 validation_failed with param naming the JSON field).
package validate

import (
	"net/http"
	"reflect"
	"strings"

	"github.com/go-playground/validator/v10"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
)

// Validator implements go-zero's httpx.Validator interface.
type Validator struct {
	v *validator.Validate
}

// New returns a Validator configured to report JSON field names as param.
func New() *Validator {
	v := validator.New(validator.WithRequiredStructEnabled())
	v.RegisterTagNameFunc(func(f reflect.StructField) string {
		name := strings.SplitN(f.Tag.Get("json"), ",", 2)[0]
		if name == "" || name == "-" {
			return f.Name
		}
		return name
	})
	return &Validator{v: v}
}

// Validate implements go-zero's httpx.Validator. It validates data and maps the
// first field error to 400 validation_failed with param set to the field.
func (v *Validator) Validate(_ *http.Request, data any) error {
	err := v.v.Struct(data)
	if err == nil {
		return nil
	}
	var ve validator.ValidationErrors
	if !asValidationErrors(err, &ve) || len(ve) == 0 {
		return err
	}
	fe := ve[0]
	return apperror.ValidationFailed(fe.Field(), messageFor(fe))
}

func asValidationErrors(err error, target *validator.ValidationErrors) bool {
	if ve, ok := err.(validator.ValidationErrors); ok {
		*target = ve
		return true
	}
	return false
}

// messageFor returns a short human-readable message for the failed tag.
func messageFor(fe validator.FieldError) string {
	switch fe.Tag() {
	case "required":
		return fe.Field() + " is required"
	case "email":
		return fe.Field() + " must be a valid email address"
	case "gt":
		return fe.Field() + " must be greater than " + fe.Param()
	case "gte":
		return fe.Field() + " must be greater than or equal to " + fe.Param()
	case "min":
		return fe.Field() + " must be at least " + fe.Param() + " characters"
	case "max":
		return fe.Field() + " must be at most " + fe.Param() + " characters"
	default:
		return fe.Field() + " is invalid"
	}
}
