-- Database baseline: application role and shared append-only guard.
-- Design: docs/operations/audit-and-privacy.md §3.2, ADR-0022.
--
-- Roles: sass_app is the NOLOGIN application role carrying the restricted
-- grants. Services connect with a login role that is a member of sass_app
-- (deployment.md §3.2 DATABASE_URL); in local/test the Compose user is granted
-- sass_app so tests can SET LOCAL ROLE sass_app. It gets read/write on regular
-- tables; migrations that create append-only tables revoke
-- UPDATE/DELETE/TRUNCATE from it explicitly.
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

-- The role running migrations (the current user: the Compose user locally, a
-- dedicated migration role in staging/prod) is a member of sass_app so it can
-- SET ROLE sass_app to verify the restricted grants. This grants membership,
-- not ownership of any data: the migration/cleanup role still needs its own
-- DDL (CREATE/DROP TABLE) permissions on the partitioned parents.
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
