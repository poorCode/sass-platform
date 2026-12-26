-- Store async usage CSV export bytes in PostgreSQL so multi-replica
-- console-api pods serve downloads from any replica (deployment.md §2.1:
-- all Go services are stateless; prod runs 2+ console-api replicas and the
-- previous per-pod emptyDir file_path 404'd on another pod). Forward
-- compatible: file_path is kept for existing rows and set to NULL by new
-- exports; file_data is populated on completion.
ALTER TABLE usage_exports ADD COLUMN file_data bytea;
