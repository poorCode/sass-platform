-- Quota Requests: members ask their Organization's Owner/Admin for a higher
-- Personal Quota (GLOSSARY.md Quota Request, ADR-0023,
-- docs/api/console-api.md §2.10 / §2.11, docs/data/quota-and-rate-limit.md §1).
--
-- One row per request, hanging off the member's Membership via the composite
-- FK (org_id, user_id) -> memberships (org_id, user_id) (the unique index on
-- that column set was added in 000010_personal_api_keys). requested_pt_micro is
-- strictly positive (micro-pt); reason is 1..500 characters; status moves
-- pending -> approved | rejected | cancelled (terminal). The partial unique
-- index guarantees at most one pending request per member at a time.

CREATE TABLE quota_requests (
    request_id         text PRIMARY KEY,
    org_id             text NOT NULL,
    user_id            text NOT NULL,
    requested_pt_micro bigint NOT NULL CHECK (requested_pt_micro > 0),
    reason             text NOT NULL CHECK (char_length(reason) BETWEEN 1 AND 500),
    status             text NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'approved', 'rejected', 'cancelled')),
    decided_by         text NULL,
    decided_at         timestamptz NULL,
    decision_note      text NULL CHECK (decision_note IS NULL OR char_length(decision_note) BETWEEN 1 AND 500),
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    -- Tenant isolation (ADR-0001): a request belongs to an Organization
    -- Membership; removing the membership cascades to its requests.
    FOREIGN KEY (org_id, user_id) REFERENCES memberships (org_id, user_id) ON DELETE CASCADE
);

-- At most one pending request per Membership (GLOSSARY.md Quota Request).
CREATE UNIQUE INDEX quota_requests_one_pending_idx
    ON quota_requests (org_id, user_id) WHERE status = 'pending';

-- Owner/Admin list ordered by created_at DESC with an optional status filter.
CREATE INDEX quota_requests_org_status_created_idx
    ON quota_requests (org_id, status, created_at DESC);

-- A member's own history ordered by created_at DESC.
CREATE INDEX quota_requests_org_user_created_idx
    ON quota_requests (org_id, user_id, created_at DESC);
