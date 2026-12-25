-- 0068 down: the labels of 0010.
UPDATE reference_items SET label = 'Estate Agent', updated_at = now() WHERE set_code = 'account_roles' AND code = 'AGENT';
UPDATE reference_items SET singular_label = 'Estate Agent', updated_at = now() WHERE set_code = 'directory_kinds' AND code = 'agents';
UPDATE directory_profiles SET role_title = 'Estate Agent' WHERE role_title = 'Independent Agent';
