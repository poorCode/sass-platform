-- Platform-level model catalog and versioned prices.
-- Design: docs/data/model-catalog.md §1-§2, §5; ADR-0009 (catalog is the
-- authoritative public contract); docs/data/metering-model.md §6 (cost matched
-- by event time against [effective_from, effective_to), integer micro-units).

CREATE EXTENSION IF NOT EXISTS btree_gist;

CREATE TABLE models (
    id                text PRIMARY KEY,
    model_name        text NOT NULL UNIQUE,
    provider          text NOT NULL,
    router_model_id   text NOT NULL,
    modalities        text[] NOT NULL CHECK (cardinality(modalities) > 0),
    context_window    integer NOT NULL CHECK (context_window > 0),
    max_output_tokens integer NOT NULL CHECK (max_output_tokens > 0),
    status            text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'disabled', 'deprecated', 'retired')),
    -- Set when the model enters deprecated; the retire notice window is
    -- measured from this timestamp (model-catalog §5).
    deprecated_at     timestamptz,
    -- Optimistic-lock version for the ops console (ops-console §4.5).
    version           bigint NOT NULL DEFAULT 1 CHECK (version > 0),
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX models_status_name_idx ON models (status, model_name);

CREATE TABLE model_prices (
    id                text PRIMARY KEY,
    model_id          text NOT NULL REFERENCES models (id) ON DELETE RESTRICT,
    input_price       bigint NOT NULL CHECK (input_price >= 0),
    output_price      bigint NOT NULL CHECK (output_price >= 0),
    cache_read_price  bigint CHECK (cache_read_price IS NULL OR cache_read_price >= 0),
    cache_write_price bigint CHECK (cache_write_price IS NULL OR cache_write_price >= 0),
    reasoning_price   bigint CHECK (reasoning_price IS NULL OR reasoning_price >= 0),
    effective_from    timestamptz NOT NULL,
    effective_to      timestamptz,
    created_at        timestamptz NOT NULL DEFAULT now(),
    CHECK (effective_to IS NULL OR effective_to > effective_from),
    -- Half-open price intervals of a model never overlap. Deferred so a
    -- transaction can add a new version and close the previous one in any order.
    CONSTRAINT model_prices_no_overlap EXCLUDE USING gist (
        model_id WITH =,
        tstzrange(effective_from, effective_to, '[)') WITH &&
    ) DEFERRABLE INITIALLY DEFERRED
);

CREATE UNIQUE INDEX model_prices_model_effective_from_idx ON model_prices (model_id, effective_from);
