-- Projects, API keys and per-project quotas.
-- Design: GLOSSARY.md (Project / API Key / Quota), ADR-0001 (composite FK
-- (org_id, project_id) references projects(org_id, id)), ADR-0002 (soft delete
-- then hard delete after 30 days), docs/data/quota-and-rate-limit.md §1.

CREATE TABLE projects (
    id          text PRIMARY KEY,
    org_id      text NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    name        text NOT NULL,
    status      text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'archived', 'deleted')),
    -- Optimistic-lock version used by quota updates (ops-console §4.5).
    version     bigint NOT NULL DEFAULT 1 CHECK (version > 0),
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    archived_at timestamptz,
    deleted_at  timestamptz,
    -- Target of the composite tenant-isolation FK (ADR-0001).
    UNIQUE (org_id, id)
);

-- Project names are unique among non-deleted projects of an org.
CREATE UNIQUE INDEX projects_org_name_active_idx ON projects (org_id, name) WHERE deleted_at IS NULL;
CREATE INDEX projects_org_created_idx ON projects (org_id, created_at);

CREATE TABLE api_keys (
    key_id       text PRIMARY KEY,
    org_id       text NOT NULL,
    project_id   text NOT NULL,
    name         text NOT NULL,
    key_hash     text NOT NULL UNIQUE,
    last4        text NOT NULL CHECK (char_length(last4) = 4),
    status       text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'disabled', 'revoked')),
    expires_at   timestamptz,
    last_used_at timestamptz,
    created_by   text NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    revoked_at   timestamptz,
    deleted_at   timestamptz,
    FOREIGN KEY (org_id, project_id) REFERENCES projects (org_id, id) ON DELETE CASCADE
);

CREATE INDEX api_keys_org_project_idx ON api_keys (org_id, project_id);
-- One non-revoked (active + disabled) key name per project is not required;
-- the console lists keys per project by creation time.
CREATE INDEX api_keys_org_project_created_idx ON api_keys (org_id, project_id, created_at DESC);

CREATE TABLE quotas (
    org_id              text NOT NULL,
    project_id          text PRIMARY KEY,
    rpm                 integer NOT NULL CHECK (rpm > 0),
    tpm                 bigint NOT NULL CHECK (tpm > 0),
    concurrency         integer NOT NULL CHECK (concurrency > 0),
    monthly_token_quota bigint NOT NULL CHECK (monthly_token_quota >= 0),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (org_id, project_id) REFERENCES projects (org_id, id) ON DELETE CASCADE
);

CREATE INDEX quotas_org_idx ON quotas (org_id);
