-- The app sessions and sign-in challenges of administrators cannot exist under the old rules.
DELETE FROM sessions WHERE scope = 'admin' AND delivery <> 'cookie';
DELETE FROM sign_in_challenges WHERE scope = 'admin' AND delivery <> 'cookie';
ALTER TABLE sessions
    ADD CONSTRAINT sessions_admin_cookie_only_check CHECK (scope <> 'admin' OR delivery = 'cookie');
ALTER TABLE sign_in_challenges
    ADD CONSTRAINT sign_in_challenges_admin_cookie_check CHECK (scope <> 'admin' OR delivery = 'cookie');
