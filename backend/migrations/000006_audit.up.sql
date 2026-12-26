-- Tenant and ops audit events: monthly partitioned, append-only.
-- Design: docs/operations/audit-and-privacy.md §1, §3; ADR-0022
-- (INSERT/SELECT-only application role + BEFORE UPDATE OR DELETE trigger),
-- docs/architecture/ops-console.md §4.6.

CREATE TABLE audit_events (
    event_id     text NOT NULL,
    org_id       text NOT NULL,
    actor        text NOT NULL,
    action       text NOT NULL,
    target_type  text NOT NULL,
    target_id    text NOT NULL,
    before       jsonb,
    after        jsonb,
    ip           text,
    user_agent   text CHECK (user_agent IS NULL OR octet_length(user_agent) <= 512),
    created_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (event_id, created_at)
) PARTITION BY RANGE (created_at);

CREATE INDEX audit_events_org_created_idx ON audit_events (org_id, created_at DESC);
CREATE INDEX audit_events_org_actor_created_idx ON audit_events (org_id, actor, created_at DESC);
CREATE INDEX audit_events_org_action_created_idx ON audit_events (org_id, action, created_at DESC);
CREATE INDEX audit_events_org_target_created_idx ON audit_events (org_id, target_type, target_id, created_at DESC);
CREATE INDEX audit_events_created_idx ON audit_events (created_at);

CREATE TABLE ops_audit_events (
    event_id     text NOT NULL,
    org_id       text,
    actor        text NOT NULL,
    action       text NOT NULL,
    target_type  text NOT NULL,
    target_id    text NOT NULL,
    before       jsonb,
    after        jsonb,
    ip           text,
    user_agent   text CHECK (user_agent IS NULL OR octet_length(user_agent) <= 512),
    created_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (event_id, created_at)
) PARTITION BY RANGE (created_at);

CREATE INDEX ops_audit_events_created_idx ON ops_audit_events (created_at DESC);
CREATE INDEX ops_audit_events_target_created_idx ON ops_audit_events (target_type, target_id, created_at DESC);
CREATE INDEX ops_audit_events_actor_created_idx ON ops_audit_events (actor, created_at DESC);

-- Append-only second line of defence: row-level guard (cloned onto every
-- partition by PostgreSQL) and a statement-level TRUNCATE guard on the parent.
CREATE TRIGGER audit_events_append_only_row
    BEFORE UPDATE OR DELETE ON audit_events
    FOR EACH ROW EXECUTE FUNCTION append_only_guard();
CREATE TRIGGER audit_events_append_only_truncate
    BEFORE TRUNCATE ON audit_events
    FOR EACH STATEMENT EXECUTE FUNCTION append_only_guard();
CREATE TRIGGER ops_audit_events_append_only_row
    BEFORE UPDATE OR DELETE ON ops_audit_events
    FOR EACH ROW EXECUTE FUNCTION append_only_guard();
CREATE TRIGGER ops_audit_events_append_only_truncate
    BEFORE TRUNCATE ON ops_audit_events
    FOR EACH STATEMENT EXECUTE FUNCTION append_only_guard();

-- Application role: INSERT and SELECT only on both audit tables.
REVOKE ALL ON audit_events, ops_audit_events FROM sass_app;
GRANT SELECT, INSERT ON audit_events, ops_audit_events TO sass_app;

-- Provision the current and next month partitions (the partition manager
-- creates later months; a missing partition fails writes loudly).
DO $$
DECLARE
    month_start date;
    part_name   text;
    lo          timestamptz;
    hi          timestamptz;
    parent      text;
    parents     text[] := ARRAY['audit_events', 'ops_audit_events'];
BEGIN
    FOR i IN 0..1 LOOP
        month_start := (date_trunc('month', now() AT TIME ZONE 'UTC') + make_interval(months => i))::date;
        lo := month_start::timestamp AT TIME ZONE 'UTC';
        hi := (month_start + interval '1 month')::timestamp AT TIME ZONE 'UTC';
        FOREACH parent IN ARRAY parents LOOP
            part_name := parent || '_' || to_char(month_start, 'YYYY_MM');
            EXECUTE format('CREATE TABLE IF NOT EXISTS %I PARTITION OF %I FOR VALUES FROM (%L) TO (%L)',
                part_name, parent, lo, hi);
            -- Default privileges grant read/write on new tables; trim the
            -- partition child back to INSERT/SELECT as well so direct access
            -- to a child cannot bypass the parent-level restriction.
            EXECUTE format('REVOKE ALL ON %I FROM sass_app', part_name);
            EXECUTE format('GRANT SELECT, INSERT ON %I TO sass_app', part_name);
        END LOOP;
    END LOOP;
END $$;
