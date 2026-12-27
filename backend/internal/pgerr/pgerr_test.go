package pgerr_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/poorCode/sass-platform/backend/internal/pgerr"
)

func TestIsUniqueViolation(t *testing.T) {
	t.Parallel()
	if pgerr.IsUniqueViolation(nil) {
		t.Error("nil error classified as unique violation")
	}
	if pgerr.IsUniqueViolation(errors.New("plain")) {
		t.Error("plain error classified as unique violation")
	}
	if pgerr.IsUniqueViolation(&pgconn.PgError{Code: "23503"}) {
		t.Error("foreign_key_violation classified as unique violation")
	}
	unique := &pgconn.PgError{Code: "23505", ConstraintName: "x_key"}
	if !pgerr.IsUniqueViolation(unique) {
		t.Error("23505 not detected")
	}
	if !pgerr.IsUniqueViolation(fmt.Errorf("insert: %w", unique)) {
		t.Error("wrapped 23505 not detected")
	}
	if pgerr.UniqueViolationCode != "23505" {
		t.Errorf("UniqueViolationCode = %q", pgerr.UniqueViolationCode)
	}
}
