-- 0078: a person's own analytics choice (API 0.80.0, FR-003 / FR-036).
--
-- NULL: never chose (the browser's own choice and Do Not Track / Global
-- Privacy Control decide). ALLOWED or REFUSED: stored on the account so it
-- follows the person to every browser and to the app.
ALTER TABLE users
    ADD COLUMN analytics_choice text
        CONSTRAINT users_analytics_choice_check CHECK (analytics_choice IN ('ALLOWED', 'REFUSED')),
    ADD COLUMN analytics_choice_at timestamptz,
    ADD CONSTRAINT users_analytics_choice_at_check CHECK ((analytics_choice IS NULL) = (analytics_choice_at IS NULL));
