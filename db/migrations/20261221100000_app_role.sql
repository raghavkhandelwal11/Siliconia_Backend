-- +goose Up
-- Ledger protection in the database (T7.6, assessment L6).
-- The API and worker connect as siliconia_app, which owns nothing: it reads and
-- writes data but cannot change the schema, cannot UPDATE, DELETE or TRUNCATE
-- the Electrons ledger or the audit log, and cannot touch goose's version
-- table. Migrations and the admin CLI keep the owner role. `migrate up` gives
-- the role its login password from APP_DATABASE_URL.
-- New append-only tables must REVOKE UPDATE, DELETE from siliconia_app in their
-- own migration: default privileges below grant every new table read/write.
-- +goose StatementBegin
DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'siliconia_app') THEN
    CREATE ROLE siliconia_app NOLOGIN;
  END IF;
END
$$;
-- +goose StatementEnd
GRANT USAGE ON SCHEMA public TO siliconia_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO siliconia_app;
GRANT USAGE, SELECT, UPDATE ON ALL SEQUENCES IN SCHEMA public TO siliconia_app;
ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO siliconia_app;
ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT USAGE, SELECT, UPDATE ON SEQUENCES TO siliconia_app;

REVOKE ALL ON goose_db_version FROM siliconia_app;
REVOKE UPDATE, DELETE ON ledger_entries, audit_log FROM siliconia_app;

-- The row trigger already blocks UPDATE and DELETE for everyone; this blocks
-- TRUNCATE too (also when another table's TRUNCATE ... CASCADE reaches it).
CREATE TRIGGER trg_ledger_no_truncate BEFORE TRUNCATE ON ledger_entries
  FOR EACH STATEMENT EXECUTE FUNCTION ledger_append_only();

-- +goose Down
DROP TRIGGER IF EXISTS trg_ledger_no_truncate ON ledger_entries;
ALTER DEFAULT PRIVILEGES IN SCHEMA public REVOKE ALL ON TABLES FROM siliconia_app;
ALTER DEFAULT PRIVILEGES IN SCHEMA public REVOKE ALL ON SEQUENCES FROM siliconia_app;
REVOKE ALL ON ALL TABLES IN SCHEMA public FROM siliconia_app;
REVOKE ALL ON ALL SEQUENCES IN SCHEMA public FROM siliconia_app;
REVOKE ALL ON SCHEMA public FROM siliconia_app;
-- The role is shared by every database on the server, so it is left in place.
