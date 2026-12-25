// Package timeparams parses and validates the RFC 3339 UTC from/to query
// parameters shared by the usage, call-record, export and audit endpoints
// (docs/api/console-api.md §4).
package timeparams

import (
	"time"

	"github.com/poorCode/sass-platform/backend/internal/apperror"
)

// ParseUTC parses an RFC 3339 timestamp. Non-UTC offsets are rejected
// (docs/api/console-api.md §4: from/to are RFC 3339 UTC).
func ParseUTC(param, value string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}, apperror.ValidationFailed(param, param+" must be an RFC 3339 UTC timestamp")
	}
	_, off := t.Zone()
	if off != 0 {
		return time.Time{}, apperror.ValidationFailed(param, param+" must be in UTC")
	}
	return t.UTC(), nil
}

// ParseOptional parses value when non-empty; otherwise returns def.
func ParseOptional(param, value string, def time.Time) (time.Time, error) {
	if value == "" {
		return def, nil
	}
	return ParseUTC(param, value)
}

// ValidateRange checks from < to (and the optional max span in days when > 0).
func ValidateRange(from, to time.Time, maxDays int) error {
	if !from.Before(to) {
		return apperror.ValidationFailed("from", "from must be before to")
	}
	if maxDays > 0 && to.Sub(from) > time.Duration(maxDays)*24*time.Hour {
		return apperror.ValidationFailed("from", "time range must be at most 366 days")
	}
	return nil
}
