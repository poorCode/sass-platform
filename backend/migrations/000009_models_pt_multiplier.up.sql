-- Per-model pt multiplier (docs/adr/0023-personal-quota-and-pt-budget-as-first-class-concepts.md,
-- GLOSSARY.md pt 倍率, docs/data/model-catalog.md §1): non-negative integer
-- micro-units where 1_000_000 = 1.000000 (list price). 0 marks a
-- 不扣预算模型 (company-covered; never deducts personal budget). Existing rows
-- default to 1.000000 (forward-compatible; up-only migrations).

ALTER TABLE models
    ADD COLUMN pt_multiplier_micro bigint NOT NULL DEFAULT 1000000
        CHECK (pt_multiplier_micro >= 0);
