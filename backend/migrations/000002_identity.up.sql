-- Identity, membership, session and ops-identity tables.
-- Design: docs/architecture/console-identity.md §1-§3, docs/architecture/ops-console.md §3,
-- docs/operations/audit-and-privacy.md §5.

CREATE TABLE organizations (
    id          text PRIMARY KEY,
    name        text NOT NULL,
    status      text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'suspended', 'deleted')),
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    deleted_at  timestamptz
);

CREATE TABLE users (
    user_id             text PRIMARY KEY,
    email               text NOT NULL CHECK (email = lower(email)),
    password_hash       text NOT NULL,
    status              text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'disabled')),
    email_verified_at   timestamptz,
    last_login_at       timestamptz,
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    deleted_at          timestamptz
);

-- Email is unique among non-deleted accounts only (soft-deleted accounts do
-- not block re-inviting the same address).
CREATE UNIQUE INDEX users_email_unique_idx ON users (email) WHERE deleted_at IS NULL;

CREATE TABLE user_identities (
    provider          text NOT NULL,
    provider_subject  text NOT NULL,
    user_id           text NOT NULL REFERENCES users (user_id) ON DELETE CASCADE,
    created_at        timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (provider, provider_subject),
    UNIQUE (user_id, provider)
);

CREATE TABLE memberships (
    mem_id      text PRIMARY KEY,
    user_id     text NOT NULL REFERENCES users (user_id) ON DELETE CASCADE,
    org_id      text NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    role        text NOT NULL CHECK (role IN ('owner', 'admin', 'developer', 'viewer')),
    status      text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'removed')),
    joined_at   timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    deleted_at  timestamptz,
    UNIQUE (user_id, org_id)
);

CREATE INDEX memberships_org_id_idx ON memberships (org_id);

CREATE TABLE invitations (
    inv_id         text PRIMARY KEY,
    org_id         text NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    email          text NOT NULL CHECK (email = lower(email)),
    role           text NOT NULL CHECK (role IN ('owner', 'admin', 'developer', 'viewer')),
    token_hash     text NOT NULL UNIQUE,
    invited_by     text NOT NULL,
    status         text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'accepted', 'revoked', 'expired')),
    expires_at     timestamptz NOT NULL,
    accepted_at    timestamptz,
    resend_count   integer NOT NULL DEFAULT 0 CHECK (resend_count >= 0 AND resend_count <= 3),
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX invitations_org_id_idx ON invitations (org_id);

-- At most one pending invitation per (org, email); re-inviting resends and
-- rotates the token of the pending row.
CREATE UNIQUE INDEX invitations_org_email_pending_idx
    ON invitations (org_id, email) WHERE status = 'pending';

CREATE TABLE sessions (
    session_id           text PRIMARY KEY,
    token_hash           text NOT NULL UNIQUE,
    user_id              text NOT NULL REFERENCES users (user_id) ON DELETE CASCADE,
    current_org_id       text REFERENCES organizations (id) ON DELETE SET NULL,
    created_at           timestamptz NOT NULL DEFAULT now(),
    last_seen_at         timestamptz NOT NULL DEFAULT now(),
    idle_expires_at      timestamptz NOT NULL,
    absolute_expires_at  timestamptz NOT NULL,
    revoked_at           timestamptz,
    ip                   text,
    user_agent           text CHECK (user_agent IS NULL OR octet_length(user_agent) <= 512)
);

CREATE INDEX sessions_user_id_idx ON sessions (user_id);

CREATE TABLE password_reset_tokens (
    token_id     text PRIMARY KEY,
    user_id      text NOT NULL REFERENCES users (user_id) ON DELETE CASCADE,
    token_hash   text NOT NULL UNIQUE,
    created_by   text NOT NULL,
    expires_at   timestamptz NOT NULL,
    used_at      timestamptz,
    created_at   timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX password_reset_tokens_user_id_idx ON password_reset_tokens (user_id);

-- Internal ops identity (docs/architecture/ops-console.md §3): fully isolated
-- from tenant users/sessions.
CREATE TABLE ops_users (
    ops_user_id   text PRIMARY KEY,
    email         text NOT NULL UNIQUE CHECK (email = lower(email)),
    password_hash text NOT NULL,
    status        text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'disabled')),
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    last_login_at timestamptz
);

CREATE TABLE ops_sessions (
    session_id           text PRIMARY KEY,
    token_hash           text NOT NULL UNIQUE,
    ops_user_id          text NOT NULL REFERENCES ops_users (ops_user_id) ON DELETE CASCADE,
    created_at           timestamptz NOT NULL DEFAULT now(),
    last_seen_at         timestamptz NOT NULL DEFAULT now(),
    idle_expires_at      timestamptz NOT NULL,
    absolute_expires_at  timestamptz NOT NULL,
    revoked_at           timestamptz,
    ip                   text,
    user_agent           text CHECK (user_agent IS NULL OR octet_length(user_agent) <= 512)
);

CREATE INDEX ops_sessions_ops_user_id_idx ON ops_sessions (ops_user_id);
