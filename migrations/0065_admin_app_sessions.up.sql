-- 0065: administrator sessions for the mobile app (API 0.64.0). An
-- administrator's sign-in challenge and session may now be handed over as a
-- bearer token (delivery 'bearer'), where the server allows it
-- (ADMIN_APP_SESSIONS). The two rules that kept them cookie-only go; the
-- API decides, and accepts a session only the way it was handed over.
--
-- Safe on a database with data: two constraints are dropped.
ALTER TABLE sessions DROP CONSTRAINT IF EXISTS sessions_admin_cookie_only_check;
ALTER TABLE sign_in_challenges DROP CONSTRAINT IF EXISTS sign_in_challenges_admin_cookie_check;
