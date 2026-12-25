ALTER TABLE directory_profiles DROP COLUMN IF EXISTS suspended_with_organisation;
ALTER TABLE organisations
    DROP COLUMN IF EXISTS suspended_by,
    DROP COLUMN IF EXISTS suspension_reason,
    DROP COLUMN IF EXISTS suspended_at;
