DROP INDEX IF EXISTS subscriptions_active_ends_idx;
ALTER TABLE subscriptions DROP COLUMN IF EXISTS ending_notified_at, DROP COLUMN IF EXISTS renewal_drafted_at;
