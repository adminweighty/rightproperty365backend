-- Scheduled renewals (API 0.75.0, BR-015): when the worker told the
-- subscriber that the subscription ends soon, and when it drafted (or
-- decided not to draft) the renewal invoice. Each happens once.
ALTER TABLE subscriptions
    ADD COLUMN ending_notified_at timestamptz,
    ADD COLUMN renewal_drafted_at timestamptz;

CREATE INDEX subscriptions_active_ends_idx ON subscriptions (ends_at) WHERE status = 'ACTIVE';
