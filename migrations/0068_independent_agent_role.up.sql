-- 0068: the role "Estate Agent" is called "Independent Agent" (API 0.67.0).
--
-- Labels only: the role code AGENT, the membership role AGENT and the
-- directory slug "agents" are unchanged. Profiles whose stored role title is
-- the old label follow; a title a person wrote themselves is left alone.
--
-- Safe on a database with data: reference labels and matching profile titles.

UPDATE reference_items SET label = 'Independent Agent', updated_at = now() WHERE set_code = 'account_roles' AND code = 'AGENT';
UPDATE reference_items SET singular_label = 'Independent Agent', updated_at = now() WHERE set_code = 'directory_kinds' AND code = 'agents';
UPDATE directory_profiles SET role_title = 'Independent Agent' WHERE role_title = 'Estate Agent';
