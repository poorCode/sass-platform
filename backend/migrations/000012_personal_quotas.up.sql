-- Personal Quota: per-Membership monthly pt budget (ADR-0023,
-- GLOSSARY.md Personal Quota / Quota Period, docs/data/quota-and-rate-limit.md §1).
--
-- One row per (org_id, user_id); a missing row means the member inherits the
-- platform default personal quota (200 pt = 200_000_000 micro-pt), while an
-- explicit row with monthly_pt_micro = 0 forbids calls. The composite FK
-- targets memberships (org_id, user_id); the unique index on that column set
-- was added in 000010_personal_api_keys (memberships_org_user_uidx).

CREATE TABLE personal_quotas (
    org_id           text NOT NULL,
    user_id          text NOT NULL,
    monthly_pt_micro bigint NOT NULL CHECK (monthly_pt_micro >= 0),
    updated_by       text NOT NULL,
    updated_at       timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (org_id, user_id),
    FOREIGN KEY (org_id, user_id) REFERENCES memberships (org_id, user_id) ON DELETE CASCADE
);
