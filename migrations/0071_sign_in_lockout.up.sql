-- Sign-in lockout (API 0.71.0): wrong passwords counted per email address
-- typed (its hash with the sign-in scope), registered or not.
CREATE TABLE sign_in_failures (
    key               bytea PRIMARY KEY,
    failures          integer NOT NULL,
    window_started_at timestamptz NOT NULL,
    locked_until      timestamptz,
    updated_at        timestamptz NOT NULL
);
CREATE INDEX sign_in_failures_updated_at_idx ON sign_in_failures (updated_at);
