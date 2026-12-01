-- 0064: pricing packages (API 0.63.0). The subscription plan becomes the one
-- thing administrators edit and professionals buy; the listing package that
-- enforces the limit mirrors it.
--
--   * listing_packages.plan_id: the subscription plan a package mirrors
--     (NULL for a package an administrator made by hand). A mirrored package
--     is written from the plan: created in a country when a subscription is
--     first paid there, and changed whenever the plan changes.
--   * listing_packages.unlimited: no limit on active listings; listing_limit
--     is then not read.
--   * subscription_plan_prices.founding_amount: the founding price beside the
--     standard one (NULL: none). It is below the standard price.
--   * subscriptions.founding: invoiced at the founding price.
--   * founding_offer: the one row that says whether the founding price is
--     offered, to how many subscribers (places) and for how long a subscriber
--     keeps it (lock_months).
--   * founding_members: the subscribers who hold a place, since when and
--     until when. One row per subscriber, never removed.
--
-- Safe on a database with data: new nullable or defaulted columns, new
-- tables, and one row.

ALTER TABLE listing_packages
    ADD COLUMN IF NOT EXISTS plan_id uuid REFERENCES subscription_plans (id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS unlimited boolean NOT NULL DEFAULT false;
CREATE INDEX IF NOT EXISTS listing_packages_plan_idx ON listing_packages (plan_id) WHERE plan_id IS NOT NULL;

ALTER TABLE subscription_plan_prices
    ADD COLUMN IF NOT EXISTS founding_amount numeric(20, 4)
        CONSTRAINT subscription_plan_prices_founding_check CHECK (founding_amount IS NULL OR (founding_amount > 0 AND founding_amount < amount));

ALTER TABLE subscriptions
    ADD COLUMN IF NOT EXISTS founding boolean NOT NULL DEFAULT false;

CREATE TABLE IF NOT EXISTS founding_offer (
    -- One row only.
    id          boolean PRIMARY KEY DEFAULT true CONSTRAINT founding_offer_one_row CHECK (id),
    enabled     boolean NOT NULL DEFAULT false,
    places      integer NOT NULL DEFAULT 100 CONSTRAINT founding_offer_places_check CHECK (places BETWEEN 0 AND 100000),
    lock_months integer NOT NULL DEFAULT 12 CONSTRAINT founding_offer_lock_months_check CHECK (lock_months BETWEEN 1 AND 120),
    updated_by  uuid REFERENCES users (id) ON DELETE SET NULL,
    updated_at  timestamptz NOT NULL DEFAULT now()
);
INSERT INTO founding_offer (id) VALUES (true) ON CONFLICT (id) DO NOTHING;

CREATE TABLE IF NOT EXISTS founding_members (
    subscriber_kind text NOT NULL CONSTRAINT founding_members_kind_check CHECK (subscriber_kind IN ('INDIVIDUAL', 'ORGANISATION')),
    subscriber_id   uuid NOT NULL,
    -- The subscription that took the place.
    subscription_id uuid REFERENCES subscriptions (id) ON DELETE SET NULL,
    claimed_at      timestamptz NOT NULL,
    locked_until    timestamptz NOT NULL,
    PRIMARY KEY (subscriber_kind, subscriber_id)
);
