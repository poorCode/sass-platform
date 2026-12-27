-- Personal API keys: at most one non-revoked key per Membership.
-- Design: GLOSSARY.md (Personal API Key / Key Rotation), ADR-0023,
-- docs/api/console-api.md §2.9, docs/architecture/data-plane-gateway.md §2.
-- Lifecycle: active -> revoked (terminal, no disabled state and no expiry).
--
-- A Personal API Key belongs to a Membership (org_id, user_id) and is bound to
-- a Project of the same Organization at issue/rotate time (the earliest active
-- Project by (created_at, id)). Key format/hash storage match api_keys
-- (`sk-` + 43 base62; only the SHA-256 hash and last4 are persisted). Revoke
-- is terminal (no soft delete: the key row is kept as revoked for audit).

CREATE TABLE personal_api_keys (
    key_id       text PRIMARY KEY,
    org_id       text NOT NULL,
    user_id      text NOT NULL,
    project_id   text NOT NULL,
    key_hash     text NOT NULL UNIQUE,
    last4        text NOT NULL CHECK (char_length(last4) = 4),
    status       text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'revoked')),
    last_used_at timestamptz,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    revoked_at   timestamptz,
    -- Tenant isolation (ADR-0001): composite FK to the bound Project.
    FOREIGN KEY (org_id, project_id) REFERENCES projects (org_id, id) ON DELETE CASCADE,
    -- Personal keys belong to an Organization Membership.
    FOREIGN KEY (org_id, user_id) REFERENCES memberships (org_id, user_id) ON DELETE CASCADE
);

-- At most one non-revoked Personal API Key per Membership (ADR-0023).
CREATE UNIQUE INDEX personal_api_keys_org_user_active_idx
    ON personal_api_keys (org_id, user_id) WHERE status <> 'revoked';

-- Lookup of all key hashes for a membership (gateway cache invalidation on
-- membership removal / user disable).
CREATE INDEX personal_api_keys_org_user_idx ON personal_api_keys (org_id, user_id);

-- A Membership is the parent of a Personal API Key: the composite FK above
-- references memberships (org_id, user_id), which PostgreSQL requires to match
-- a unique constraint on the same column set. memberships has UNIQUE
-- (user_id, org_id) from 000002_identity; add the (org_id, user_id) index for
-- ordered lookups and to satisfy the FK target explicitly.
CREATE UNIQUE INDEX IF NOT EXISTS memberships_org_user_uidx ON memberships (org_id, user_id);
