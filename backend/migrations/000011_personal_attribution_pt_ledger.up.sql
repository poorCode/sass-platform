-- Personal attribution and pt cost ledger (ADR-0023,
-- docs/data/metering-model.md §4-§6, T-PQ-04):
--
--   - usage_events / call_records gain a nullable user_id column: personal API
--     key calls record the owning user; project key calls leave it NULL.
--   - usage_aggregates gains a user_id dimension (NOT NULL DEFAULT '',
--     project key rows use '') and includes it in the primary key so the
--     incremental upserts and the daily rebuild group by the same dimension.
--   - usage_costs is the append-only pt ledger: one row per metered call in
--     the same transaction as usage_events, snapshotting the list cost,
--     multiplier and pt at event time (monthly RANGE partitioned by
--     event_time, same append-only grants/triggers and 24-month retention as
--     usage_events).

ALTER TABLE usage_events ADD COLUMN user_id text NULL;
ALTER TABLE call_records ADD COLUMN user_id text NULL;

CREATE INDEX usage_events_org_user_time_idx ON usage_events (org_id, user_id, event_time)
    WHERE user_id IS NOT NULL;

ALTER TABLE usage_aggregates ADD COLUMN user_id text NOT NULL DEFAULT '';

-- Replace the primary key to include the user_id dimension. The partition key
-- (bucket_start) stays part of the key, so PostgreSQL propagates the new
-- primary key to every partition child.
ALTER TABLE usage_aggregates DROP CONSTRAINT usage_aggregates_pkey;
ALTER TABLE usage_aggregates
    ADD CONSTRAINT usage_aggregates_pkey
    PRIMARY KEY (granularity, bucket_start, project_id, api_key_id, model_id, user_id);

CREATE INDEX usage_aggregates_org_user_bucket_idx ON usage_aggregates (org_id, user_id, granularity, bucket_start);

-- pt ledger: append-only, monthly RANGE partitioned by event_time.
CREATE TABLE usage_costs (
    request_id        text NOT NULL,
    event_time        timestamptz NOT NULL,
    org_id            text NOT NULL,
    project_id        text NOT NULL,
    api_key_id        text NOT NULL,
    user_id           text NULL,
    model_id          text NOT NULL,
    model_name        text NOT NULL,
    list_cost_micro   bigint NOT NULL CHECK (list_cost_micro >= 0),
    multiplier_micro  bigint NOT NULL CHECK (multiplier_micro >= 0),
    pt_micro          bigint NOT NULL CHECK (pt_micro >= 0),
    price_version_id  text NULL,
    created_at        timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (request_id, event_time)
) PARTITION BY RANGE (event_time);

CREATE INDEX usage_costs_org_user_time_idx ON usage_costs (org_id, user_id, event_time);
CREATE INDEX usage_costs_org_time_idx ON usage_costs (org_id, event_time);

-- Append-only second line of defence: row-level guard (cloned onto every
-- partition by PostgreSQL) and a statement-level TRUNCATE guard on the parent.
CREATE TRIGGER usage_costs_append_only_row
    BEFORE UPDATE OR DELETE ON usage_costs
    FOR EACH ROW EXECUTE FUNCTION append_only_guard();
CREATE TRIGGER usage_costs_append_only_truncate
    BEFORE TRUNCATE ON usage_costs
    FOR EACH STATEMENT EXECUTE FUNCTION append_only_guard();

-- Application role: INSERT/SELECT only on usage_costs (partitions included).
REVOKE ALL ON usage_costs FROM sass_app;
GRANT SELECT, INSERT ON usage_costs TO sass_app;

-- Provision the current and next month partitions (the partition manager
-- creates later months; a missing partition fails writes loudly).
DO $$
DECLARE
    month_start date;
    part_name   text;
    lo          timestamptz;
    hi          timestamptz;
BEGIN
    FOR i IN 0..1 LOOP
        month_start := (date_trunc('month', now() AT TIME ZONE 'UTC') + make_interval(months => i))::date;
        lo := month_start::timestamp AT TIME ZONE 'UTC';
        hi := (month_start + interval '1 month')::timestamp AT TIME ZONE 'UTC';
        part_name := 'usage_costs_' || to_char(month_start, 'YYYY_MM');
        EXECUTE format('CREATE TABLE IF NOT EXISTS %I PARTITION OF usage_costs FOR VALUES FROM (%L) TO (%L)',
            part_name, lo, hi);
        -- Default privileges grant read/write on new tables; trim the partition
        -- child back to INSERT/SELECT as well so direct access to a child
        -- cannot bypass the parent-level restriction.
        EXECUTE format('REVOKE ALL ON %I FROM sass_app', part_name);
        EXECUTE format('GRANT SELECT, INSERT ON %I TO sass_app', part_name);
    END LOOP;
END $$;
