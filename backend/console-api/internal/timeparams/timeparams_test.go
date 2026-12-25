package timeparams_test

import (
	"errors"
	"testing"
	"time"

	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/console-api/internal/timeparams"
)

func TestParseUTC(t *testing.T) {
	t.Parallel()
	got, err := timeparams.ParseUTC("from", "2026-01-02T03:04:05Z")
	if err != nil || !got.Equal(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)) {
		t.Fatalf("ParseUTC = %v, %v", got, err)
	}
	for _, bad := range []string{"", "2026-01-02", "2026-01-02T03:04:05+08:00", "nope"} {
		_, err := timeparams.ParseUTC("from", bad)
		var aerr *apperror.Error
		if !errors.As(err, &aerr) || aerr.Code != "validation_failed" || aerr.Param == nil || *aerr.Param != "from" {
			t.Errorf("ParseUTC(%q) err = %v, want validation_failed param=from", bad, err)
		}
	}
}

func TestParseOptionalAndValidateRange(t *testing.T) {
	t.Parallel()
	def := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if got, err := timeparams.ParseOptional("to", "", def); err != nil || !got.Equal(def) {
		t.Fatalf("ParseOptional default = %v, %v", got, err)
	}
	good := def.Add(24 * time.Hour)
	if got, err := timeparams.ParseOptional("to", good.Format(time.RFC3339), def); err != nil || !got.Equal(good) {
		t.Fatalf("ParseOptional explicit = %v, %v", got, err)
	}
	if err := timeparams.ValidateRange(def, good, 366); err != nil {
		t.Fatalf("ValidateRange valid: %v", err)
	}
	if err := timeparams.ValidateRange(good, def, 366); err == nil {
		t.Fatal("from > to accepted")
	}
	if err := timeparams.ValidateRange(def, def.Add(367*24*time.Hour), 366); err == nil {
		t.Fatal("range > 366 days accepted")
	}
}
