-- 0070 down. Refused by the checks below while a plan or a subscription uses
-- what this migration added (a new period, the ANY kind): retire or remove
-- those first.
ALTER TABLE listing_package_assignments DROP COLUMN IF EXISTS listing_limit;

DROP INDEX IF EXISTS subscriptions_one_pending_key;
CREATE UNIQUE INDEX IF NOT EXISTS subscriptions_one_pending_key ON subscriptions (subscriber_kind, subscriber_id)
    WHERE status = 'PENDING_PAYMENT';

ALTER TABLE subscriptions
    DROP COLUMN IF EXISTS quantity,
    DROP COLUMN IF EXISTS category,
    DROP COLUMN IF EXISTS unit_label;
ALTER TABLE subscriptions DROP CONSTRAINT IF EXISTS subscriptions_period_check;
ALTER TABLE subscriptions ADD CONSTRAINT subscriptions_period_check CHECK (period IN ('QUARTERLY', 'YEARLY'));

ALTER TABLE subscription_plan_prices DROP CONSTRAINT IF EXISTS subscription_plan_prices_period_check;
ALTER TABLE subscription_plan_prices ADD CONSTRAINT subscription_plan_prices_period_check CHECK (period IN ('QUARTERLY', 'YEARLY'));

ALTER TABLE subscription_plans DROP CONSTRAINT IF EXISTS subscription_plans_subscriber_kind_check;
ALTER TABLE subscription_plans ADD CONSTRAINT subscription_plans_subscriber_kind_check
    CHECK (subscriber_kind IN ('INDIVIDUAL', 'ORGANISATION'));

DROP INDEX IF EXISTS subscription_plans_code_key;
ALTER TABLE subscription_plans
    DROP COLUMN IF EXISTS code,
    DROP COLUMN IF EXISTS category,
    DROP COLUMN IF EXISTS unit_label,
    DROP COLUMN IF EXISTS min_units,
    DROP COLUMN IF EXISTS max_units,
    DROP COLUMN IF EXISTS offer_ends_on;
