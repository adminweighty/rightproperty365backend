-- 0070: the fees and pricing schedule (API 0.70.0). Plans can now carry every
-- line of the schedule: a fee per property (or per person, post, venue ...)
-- bought in a quantity, terms from a week to a year, and plans outside the
-- listing plans (directory profiles, seeker plans, checks, add-ons).
--
--   * subscription_plans.code: a stable code (NULL for a plan made by hand);
--     the schedule is loaded by it.
--   * subscription_plans.category: what kind of fee the plan is. A subscriber
--     holds one LISTINGS plan at a time; plans of the other categories are
--     held beside it.
--   * subscription_plans.unit_label, min_units, max_units: a plan with a
--     unit_label is priced per unit ('property') and bought in a quantity
--     between min_units and max_units (NULL: no upper limit).
--   * subscription_plans.offer_ends_on: the last day the plan can be taken.
--   * subscription_plans.subscriber_kind may be ANY: a person, or an
--     organisation its owner names.
--   * periods WEEKLY, FORTNIGHTLY, MONTHLY, TWO_MONTHS and ONE_OFF.
--   * subscriptions.quantity, category, unit_label: what was invoiced.
--   * one request waiting for payment per subscriber and plan (it was per
--     subscriber); the one-LISTINGS-plan rule is kept by the service under
--     the subscriber's row locks.
--   * listing_package_assignments.listing_limit: the number of listings the
--     subscription paid for, read instead of the package's own limit.
--
-- Safe on a database with data: defaulted columns and wider checks.

ALTER TABLE subscription_plans
    ADD COLUMN IF NOT EXISTS code text CONSTRAINT subscription_plans_code_check CHECK (code ~ '^[A-Z][A-Z0-9_]{1,47}$'),
    ADD COLUMN IF NOT EXISTS category text NOT NULL DEFAULT 'LISTINGS'
        CONSTRAINT subscription_plans_category_check CHECK (category IN ('LISTINGS', 'HOSTING', 'DIRECTORY', 'SEEKER', 'CHECK', 'ADDON')),
    ADD COLUMN IF NOT EXISTS unit_label text NOT NULL DEFAULT '' CONSTRAINT subscription_plans_unit_label_check CHECK (char_length(unit_label) <= 30),
    ADD COLUMN IF NOT EXISTS min_units integer NOT NULL DEFAULT 1 CONSTRAINT subscription_plans_min_units_check CHECK (min_units >= 1),
    ADD COLUMN IF NOT EXISTS max_units integer CONSTRAINT subscription_plans_max_units_check CHECK (max_units IS NULL OR max_units >= min_units),
    ADD COLUMN IF NOT EXISTS offer_ends_on date;
CREATE UNIQUE INDEX IF NOT EXISTS subscription_plans_code_key ON subscription_plans (code) WHERE code IS NOT NULL;

ALTER TABLE subscription_plans DROP CONSTRAINT IF EXISTS subscription_plans_subscriber_kind_check;
ALTER TABLE subscription_plans ADD CONSTRAINT subscription_plans_subscriber_kind_check
    CHECK (subscriber_kind IN ('INDIVIDUAL', 'ORGANISATION', 'ANY'));

ALTER TABLE subscription_plan_prices DROP CONSTRAINT IF EXISTS subscription_plan_prices_period_check;
ALTER TABLE subscription_plan_prices ADD CONSTRAINT subscription_plan_prices_period_check
    CHECK (period IN ('ONE_OFF', 'WEEKLY', 'FORTNIGHTLY', 'MONTHLY', 'TWO_MONTHS', 'QUARTERLY', 'YEARLY'));

ALTER TABLE subscriptions DROP CONSTRAINT IF EXISTS subscriptions_period_check;
ALTER TABLE subscriptions ADD CONSTRAINT subscriptions_period_check
    CHECK (period IN ('ONE_OFF', 'WEEKLY', 'FORTNIGHTLY', 'MONTHLY', 'TWO_MONTHS', 'QUARTERLY', 'YEARLY'));
ALTER TABLE subscriptions
    ADD COLUMN IF NOT EXISTS quantity integer NOT NULL DEFAULT 1 CONSTRAINT subscriptions_quantity_check CHECK (quantity >= 1),
    ADD COLUMN IF NOT EXISTS category text NOT NULL DEFAULT 'LISTINGS'
        CONSTRAINT subscriptions_category_check CHECK (category IN ('LISTINGS', 'HOSTING', 'DIRECTORY', 'SEEKER', 'CHECK', 'ADDON')),
    ADD COLUMN IF NOT EXISTS unit_label text NOT NULL DEFAULT '';

DROP INDEX IF EXISTS subscriptions_one_pending_key;
CREATE UNIQUE INDEX IF NOT EXISTS subscriptions_one_pending_key ON subscriptions (subscriber_kind, subscriber_id, plan_id)
    WHERE status = 'PENDING_PAYMENT';

ALTER TABLE listing_package_assignments
    ADD COLUMN IF NOT EXISTS listing_limit integer CONSTRAINT listing_package_assignments_limit_check CHECK (listing_limit IS NULL OR listing_limit >= 1);
