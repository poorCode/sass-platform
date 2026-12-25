-- Database baseline: application role and shared append-only guard.
-- Design: docs/operations/audit-and-privacy.md §3.2, ADR-0022.
--
-- The application DB role (sass_app) is what services connect as. It gets
-- read/write on regular tables; migrations that create append-only tables
-- revoke UPDATE/DELETE/TRUNCATE from it explicitly.
-- Roles are cluster-wide, so concurrent migrations in separate databases may
-- race to create it; duplicate_object is benign.
DO $$
BEGIN
    CREATE ROLE sass_app NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE;
EXCEPTION WHEN duplicate_object THEN
    NULL;
END $$;

GRANT USAGE ON SCHEMA public TO sass_app;
ALTER DEFAULT PRIVILEGES IN SCHEMA public
    GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO sass_app;

-- The role that runs migrations (the current user, e.g. the Compose user or
-- a dedicated migration role) may SET ROLE sass_app to verify privileges.
GRANT sass_app TO CURRENT_USER;

-- Second line of defence for append-only tables: a row-level BEFORE UPDATE OR
-- DELETE guard (cloned onto every partition child by PostgreSQL) and a
-- statement-level BEFORE TRUNCATE guard on the parent.
CREATE OR REPLACE FUNCTION append_only_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'append-only table';
END
$$;
