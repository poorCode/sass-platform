-- Metering fact tables, monthly RANGE partitioned, append-only.
-- Design: docs/data/metering-model.md §4, §5, §7; ADR-0002 (facts outlive
-- tenant metadata: no FKs to tenant rows), ADR-0005 (monthly partitions,
-- expired partitions DROP), docs/operations/testing-strategy.md §3.3.
--
-- Idempotency: PostgreSQL requires the partition key in every unique
-- constraint of a partitioned table, so a partitioned detail table cannot
-- enforce a global UNIQUE(request_id) on its own. The consumer's documented
-- statement `INSERT ... ON CONFLICT (request_id) DO NOTHING` targets the small
-- unpartitioned registry tables usage_event_keys / call_record_keys below:
--
--   BEGIN;
--   INSERT INTO usage_event_keys (request_id, event_time) VALUES ($1, $2)
--       ON CONFLICT (request_id) DO NOTHING;
--   -- only when 1 row was inserted: insert the detail rows + increment aggregates
--   INSERT INTO usage_events (...) VALUES (...);
--   INSERT INTO call_records (...) VALUES (...);
--   COMMIT;
--
-- See docs/data/metering-model.md §5 for the transaction contract.

CREATE TABLE usage_event_keys (
    request_id  text PRIMARY KEY,
    event_time  timestamptz NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE call_record_keys (
    request_id   text PRIMARY KEY,
    recorded_at  timestamptz NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE usage_events (
    request_id        text NOT NULL,
    org_id            text NOT NULL,
    project_id        text NOT NULL,
    api_key_id        text NOT NULL,
    model_id          text NOT NULL,
    model_name        text NOT NULL,
    input_tokens      bigint NOT NULL CHECK (input_tokens >= 0),
    output_tokens     bigint NOT NULL CHECK (output_tokens >= 0),
    cache_read_tokens bigint NOT NULL DEFAULT 0 CHECK (cache_read_tokens >= 0),
    total_tokens      bigint NOT NULL CHECK (total_tokens >= 0),
    estimated         boolean NOT NULL DEFAULT false,
    status            text NOT NULL CHECK (status IN ('success', 'interrupted')),
    upstream_usage    jsonb,
    event_time        timestamptz NOT NULL,
    ingested_at       timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (request_id, event_time)
) PARTITION BY RANGE (event_time);

CREATE INDEX usage_events_org_project_time_idx ON usage_events (org_id, project_id, event_time);
CREATE INDEX usage_events_project_model_time_idx ON usage_events (project_id, model_id, event_time);
CREATE INDEX usage_events_key_time_idx ON usage_events (api_key_id, event_time);

CREATE TABLE call_records (
    request_id          text NOT NULL,
    org_id              text NOT NULL,
    project_id          text NOT NULL,
    api_key_id          text NOT NULL,
    client_request_id   text CHECK (client_request_id IS NULL OR char_length(client_request_id) <= 512),
    upstream_request_id text,
    endpoint            text NOT NULL,
    stream              boolean NOT NULL DEFAULT false,
    model               text,
    http_status         integer NOT NULL,
    error_code          text,
    error_message       text,
    latency_ms          integer NOT NULL CHECK (latency_ms >= 0),
    ttft_ms             integer CHECK (ttft_ms IS NULL OR ttft_ms >= 0),
    metered             boolean NOT NULL DEFAULT false,
    usage_note          text,
    token_snapshot      jsonb,
    upstream_error      jsonb,
    recorded_at         timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (request_id, recorded_at)
) PARTITION BY RANGE (recorded_at);

CREATE INDEX call_records_org_project_time_idx ON call_records (org_id, project_id, recorded_at);
CREATE INDEX call_records_org_error_time_idx ON call_records (org_id, error_code, recorded_at);

CREATE TABLE usage_aggregates (
    granularity         text NOT NULL CHECK (granularity IN ('hour', 'day')),
    bucket_start        timestamptz NOT NULL,
    org_id              text NOT NULL,
    project_id          text NOT NULL,
    api_key_id          text NOT NULL,
    model_id            text NOT NULL,
    requests            bigint NOT NULL DEFAULT 0 CHECK (requests >= 0),
    input_tokens        bigint NOT NULL DEFAULT 0 CHECK (input_tokens >= 0),
    output_tokens       bigint NOT NULL DEFAULT 0 CHECK (output_tokens >= 0),
    cache_read_tokens   bigint NOT NULL DEFAULT 0 CHECK (cache_read_tokens >= 0),
    total_tokens        bigint NOT NULL DEFAULT 0 CHECK (total_tokens >= 0),
    interrupted_requests bigint NOT NULL DEFAULT 0 CHECK (interrupted_requests >= 0),
    estimated_events    bigint NOT NULL DEFAULT 0 CHECK (estimated_events >= 0),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (granularity, bucket_start, project_id, api_key_id, model_id)
) PARTITION BY RANGE (bucket_start);

CREATE INDEX usage_aggregates_org_bucket_idx ON usage_aggregates (org_id, granularity, bucket_start);

-- Provision the partition for the month the migration runs in and the next
-- month. Later months are created by the partition manager job; a missing
-- partition makes the write fail loudly instead of silently landing elsewhere.
DO $$
DECLARE
    month_start date;
    part_name   text;
    lo          timestamptz;
    hi          timestamptz;
    parent      text;
    parents     text[] := ARRAY['usage_events', 'call_records', 'usage_aggregates'];
BEGIN
    FOR i IN 0..1 LOOP
        month_start := (date_trunc('month', now() AT TIME ZONE 'UTC') + make_interval(months => i))::date;
        lo := month_start::timestamp AT TIME ZONE 'UTC';
        hi := (month_start + interval '1 month')::timestamp AT TIME ZONE 'UTC';
        FOREACH parent IN ARRAY parents LOOP
            part_name := parent || '_' || to_char(month_start, 'YYYY_MM');
            EXECUTE format('CREATE TABLE IF NOT EXISTS %I PARTITION OF %I FOR VALUES FROM (%L) TO (%L)',
                part_name, parent, lo, hi);
        END LOOP;
    END LOOP;
END $$;

-- Append-only for the two detail tables and their dedup registries (ADR-0002,
-- metering-model §4-§5): the row-level guard is cloned onto every partition
-- by PostgreSQL; TRUNCATE is guarded on the parent. usage_aggregates stays
-- read/write (incremental upserts and the daily rebuild replace buckets).
CREATE TRIGGER usage_events_append_only_row
    BEFORE UPDATE OR DELETE ON usage_events
    FOR EACH ROW EXECUTE FUNCTION append_only_guard();
CREATE TRIGGER usage_events_append_only_truncate
    BEFORE TRUNCATE ON usage_events
    FOR EACH STATEMENT EXECUTE FUNCTION append_only_guard();
CREATE TRIGGER call_records_append_only_row
    BEFORE UPDATE OR DELETE ON call_records
    FOR EACH ROW EXECUTE FUNCTION append_only_guard();
CREATE TRIGGER call_records_append_only_truncate
    BEFORE TRUNCATE ON call_records
    FOR EACH STATEMENT EXECUTE FUNCTION append_only_guard();

-- Application role: INSERT/SELECT only on the detail tables and the dedup
-- registries (partitions included, so direct child access cannot bypass the
-- parent restriction); read/write on usage_aggregates. The registry keys are
-- pruned by the partition maintenance job once the matching detail partition
-- is dropped (T-MT-07), so they carry no append-only trigger.
REVOKE ALL ON usage_events, call_records, usage_event_keys, call_record_keys FROM sass_app;
GRANT SELECT, INSERT ON usage_events, call_records, usage_event_keys, call_record_keys TO sass_app;

DO $$
DECLARE
    child text;
BEGIN
    FOR child IN
        SELECT c.relname
        FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid
        WHERE i.inhparent IN ('usage_events'::regclass, 'call_records'::regclass)
    LOOP
        EXECUTE format('REVOKE ALL ON %I FROM sass_app', child);
        EXECUTE format('GRANT SELECT, INSERT ON %I TO sass_app', child);
    END LOOP;
END $$;
