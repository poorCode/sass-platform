-- Async usage CSV export jobs (IMP-08).
-- Design: docs/api/console-api.md §2.6 (POST /usage/exports, GET
-- /usage/exports/:id), docs/data/metering-model.md §8 (UsageEvent-level CSV,
-- ~1M row cap), ADR-0001 (tenant scoping: org_id on every tenant table,
-- T-ISO-06).

CREATE TABLE usage_exports (
    id          text PRIMARY KEY,
    org_id      text NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    created_by  text NOT NULL,
    status      text NOT NULL DEFAULT 'pending'
                CHECK (status IN ('pending', 'running', 'completed', 'failed', 'expired')),
    -- Filter parameters captured at submission time (same semantics as
    -- GET /usage: granularity hour|day, optional project/key/model filters,
    -- half-open UTC range [from_ts, to_ts)).
    granularity text NOT NULL CHECK (granularity IN ('hour', 'day')),
    project_id  text,
    api_key_id  text,
    model       text,
    from_ts     timestamptz NOT NULL,
    to_ts       timestamptz NOT NULL,
    row_count   bigint CHECK (row_count IS NULL OR row_count >= 0),
    file_path   text,
    error       text,
    created_at  timestamptz NOT NULL DEFAULT now(),
    started_at  timestamptz,
    completed_at timestamptz,
    expires_at  timestamptz NOT NULL,
    CHECK (to_ts > from_ts)
);

CREATE INDEX usage_exports_org_created_idx ON usage_exports (org_id, created_at DESC, id DESC);
CREATE INDEX usage_exports_pending_idx ON usage_exports (created_at) WHERE status = 'pending';
