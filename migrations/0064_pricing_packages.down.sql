DROP TABLE IF EXISTS founding_members;
DROP TABLE IF EXISTS founding_offer;
ALTER TABLE subscriptions DROP COLUMN IF EXISTS founding;
ALTER TABLE subscription_plan_prices DROP COLUMN IF EXISTS founding_amount;
DROP INDEX IF EXISTS listing_packages_plan_idx;
ALTER TABLE listing_packages
    DROP COLUMN IF EXISTS unlimited,
    DROP COLUMN IF EXISTS plan_id;
