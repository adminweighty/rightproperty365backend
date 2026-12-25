-- 0067 down: the headings and order of 0010.
UPDATE reference_items SET label = 'Estate Agents', updated_at = now() WHERE set_code = 'directory_kinds' AND code = 'agents';
UPDATE reference_items SET sort_order = 30, updated_at = now() WHERE set_code = 'directory_kinds' AND code = 'developers';
UPDATE reference_items SET sort_order = 40, updated_at = now() WHERE set_code = 'directory_kinds' AND code = 'property-managers';
