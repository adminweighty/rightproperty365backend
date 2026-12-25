-- Customer challenges waiting for an authenticator are ended first, so the
-- check can come back.
UPDATE sign_in_challenges SET consumed_at = now() WHERE code_verified_at IS NOT NULL AND scope <> 'admin' AND consumed_at IS NULL;
UPDATE sign_in_challenges SET code_verified_at = NULL WHERE code_verified_at IS NOT NULL AND scope <> 'admin';
ALTER TABLE sign_in_challenges DROP CONSTRAINT IF EXISTS sign_in_challenges_mfa_admin_only;
ALTER TABLE sign_in_challenges ADD CONSTRAINT sign_in_challenges_mfa_admin_only CHECK (code_verified_at IS NULL OR scope = 'admin');
