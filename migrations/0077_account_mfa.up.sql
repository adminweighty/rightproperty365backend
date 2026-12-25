-- Two-step sign-in with an authenticator app for every account (API 0.79.0,
-- FR-001). The tables of 0042_admin_mfa already hold one authenticator and
-- its recovery codes per USER, whatever the user is, so they are reused as
-- they are (their names keep the "admin_" they were created with). The only
-- thing that tied the second factor to administrators in the schema was
-- this check: a sign-in challenge of a customer may now also wait for the
-- authenticator after the emailed code.
ALTER TABLE sign_in_challenges DROP CONSTRAINT IF EXISTS sign_in_challenges_mfa_admin_only;
