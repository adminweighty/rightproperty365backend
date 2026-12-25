ALTER TABLE users
    DROP CONSTRAINT IF EXISTS users_analytics_choice_at_check,
    DROP COLUMN IF EXISTS analytics_choice_at,
    DROP COLUMN IF EXISTS analytics_choice;
