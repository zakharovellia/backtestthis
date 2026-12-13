BEGIN;

ALTER TABLE backtestthis.users ALTER COLUMN is_allowed SET DEFAULT true;

INSERT INTO backtestthis.schema_migrations (version) VALUES ('008_allow_new_users');

COMMIT;
