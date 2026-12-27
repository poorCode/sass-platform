package ops_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/poorCode/sass-platform/backend/internal/ptcalc"
	"github.com/poorCode/sass-platform/backend/ops-api/internal/ops"
)

// T-PQ-08 / T-PQ-10 (ops service): a new model defaults to 1.000000, 0 marks a
// 不扣预算模型, negative is 400 validation_failed param pt_multiplier_micro,
// PATCH changes it under the optimistic version lock and writes the ops audit
// before/after with pt_multiplier_micro.
func TestModels_PTMultiplierCreatePatchAndAudit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()

	// Omitted -> default 1_000_000.
	m, err := f.svc.CreateModel(ctx, f.actor, ops.CreateModelInput{
		ModelName: "pt-default", Provider: "p", RouterModelID: "r",
		Modalities: []string{"text"}, ContextWindow: 1, MaxOutputTokens: 1,
	})
	if err != nil {
		t.Fatalf("CreateModel: %v", err)
	}
	if m.PTMultiplierMicro != ptcalc.DefaultMultiplierMicro {
		t.Fatalf("default PTMultiplierMicro = %d, want %d", m.PTMultiplierMicro, ptcalc.DefaultMultiplierMicro)
	}
	got, err := f.svc.GetModel(ctx, m.ID)
	if err != nil || got.PTMultiplierMicro != ptcalc.DefaultMultiplierMicro {
		t.Fatalf("GetModel PTMultiplierMicro = %+v err=%v", got, err)
	}

	// Explicit 0 (不扣预算模型) and a fractional multiplier are stored.
	zero := int64(0)
	nonBudget, err := f.svc.CreateModel(ctx, f.actor, ops.CreateModelInput{
		ModelName: "pt-zero", Provider: "p", RouterModelID: "r",
		Modalities: []string{"text"}, ContextWindow: 1, MaxOutputTokens: 1,
		PTMultiplierMicro: &zero,
	})
	if err != nil || nonBudget.PTMultiplierMicro != 0 {
		t.Fatalf("create non-budget = %+v err=%v", nonBudget, err)
	}
	half := int64(500_000)
	discount, err := f.svc.CreateModel(ctx, f.actor, ops.CreateModelInput{
		ModelName: "pt-half", Provider: "p", RouterModelID: "r",
		Modalities: []string{"text"}, ContextWindow: 1, MaxOutputTokens: 1,
		PTMultiplierMicro: &half,
	})
	if err != nil || discount.PTMultiplierMicro != 500_000 {
		t.Fatalf("create half = %+v err=%v", discount, err)
	}

	// Negative on create -> 400 validation_failed param pt_multiplier_micro.
	neg := int64(-1)
	_, err = f.svc.CreateModel(ctx, f.actor, ops.CreateModelInput{
		ModelName: "pt-negative", Provider: "p", RouterModelID: "r",
		Modalities: []string{"text"}, ContextWindow: 1, MaxOutputTokens: 1,
		PTMultiplierMicro: &neg,
	})
	assertAppErr(t, err, 400, "validation_failed")
	var appErr *apperror.Error
	if !errors.As(err, &appErr) || appErr.Param == nil || *appErr.Param != "pt_multiplier_micro" {
		t.Fatalf("negative create param = %v, want pt_multiplier_micro", err)
	}

	// PATCH negative multiplier -> 400 validation_failed param pt_multiplier_micro.
	_, err = f.svc.PatchModel(ctx, f.actor, ops.PatchModelInput{
		ID: m.ID, Version: m.Version, PTMultiplierMicro: &neg,
	})
	assertAppErr(t, err, 400, "validation_failed")
	if !errors.As(err, &appErr) || appErr.Param == nil || *appErr.Param != "pt_multiplier_micro" {
		t.Fatalf("negative patch param = %v, want pt_multiplier_micro", err)
	}

	// PATCH multiplier bumps version and updates the model.
	mult := int64(1_500_000)
	patched, err := f.svc.PatchModel(ctx, f.actor, ops.PatchModelInput{
		ID: m.ID, Version: m.Version, PTMultiplierMicro: &mult,
	})
	if err != nil {
		t.Fatalf("PatchModel: %v", err)
	}
	if patched.PTMultiplierMicro != 1_500_000 || patched.Version != 2 {
		t.Fatalf("patched = %+v", patched)
	}

	// Ops audit before/after contain pt_multiplier_micro (both values).
	var beforeJSON, afterJSON []byte
	if err := f.db.QueryRow(`SELECT before, after FROM ops_audit_events
		WHERE action = 'model.updated' AND target_id = $1 ORDER BY created_at DESC LIMIT 1`, m.ID).Scan(&beforeJSON, &afterJSON); err != nil {
		t.Fatalf("query model.updated audit: %v", err)
	}
	var before, after map[string]any
	if err := json.Unmarshal(beforeJSON, &before); err != nil {
		t.Fatalf("unmarshal before: %v", err)
	}
	if err := json.Unmarshal(afterJSON, &after); err != nil {
		t.Fatalf("unmarshal after: %v", err)
	}
	if before["pt_multiplier_micro"] != float64(1_000_000) || after["pt_multiplier_micro"] != float64(1_500_000) {
		t.Fatalf("updated audit before/after pt_multiplier_micro = %v / %v", before["pt_multiplier_micro"], after["pt_multiplier_micro"])
	}

	// Stale version -> 409 conflict even when changing the multiplier.
	_, err = f.svc.PatchModel(ctx, f.actor, ops.PatchModelInput{
		ID: m.ID, Version: 1, PTMultiplierMicro: &zero,
	})
	assertAppErr(t, err, 409, "conflict")

	// model.created audit for the non-budget model records pt_multiplier_micro 0.
	var createdAfter []byte
	if err := f.db.QueryRow(`SELECT after FROM ops_audit_events WHERE action = 'model.created' AND target_id = $1`, nonBudget.ID).Scan(&createdAfter); err != nil {
		t.Fatalf("query model.created audit: %v", err)
	}
	var created map[string]any
	if err := json.Unmarshal(createdAfter, &created); err != nil {
		t.Fatal(err)
	}
	if created["pt_multiplier_micro"] != float64(0) {
		t.Fatalf("created audit pt_multiplier_micro = %v, want 0", created["pt_multiplier_micro"])
	}

	// List carries the multiplier.
	page, err := f.svc.ListModels(ctx, ops.ListModelsInput{})
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]int64{}
	for _, it := range page.Items {
		byName[it.ModelName] = it.PTMultiplierMicro
	}
	if byName["pt-default"] != 1_500_000 || byName["pt-zero"] != 0 || byName["pt-half"] != 500_000 {
		t.Fatalf("list multipliers = %v", byName)
	}
}
