DROP INDEX IF EXISTS property_requests_unanswered_idx;
ALTER TABLE property_requests DROP COLUMN IF EXISTS unanswered_reminded_at, DROP COLUMN IF EXISTS unanswered_escalated_at;
