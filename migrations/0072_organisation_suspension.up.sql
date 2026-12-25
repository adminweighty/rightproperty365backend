-- Suspending an organisation (API 0.72.0, BR-018): why, when and by whom, and
-- which of its directory profiles left public view with it (so reinstating
-- brings back exactly those).
ALTER TABLE organisations
    ADD COLUMN suspended_at      timestamptz,
    ADD COLUMN suspension_reason text,
    ADD COLUMN suspended_by      uuid REFERENCES users (id) ON DELETE SET NULL;

ALTER TABLE directory_profiles
    ADD COLUMN suspended_with_organisation boolean NOT NULL DEFAULT false;
