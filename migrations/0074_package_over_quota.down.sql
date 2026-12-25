DROP TABLE IF EXISTS package_over_quota;
DROP INDEX IF EXISTS listings_quota_hidden;
ALTER TABLE listings DROP COLUMN IF EXISTS quota_hidden_at;
