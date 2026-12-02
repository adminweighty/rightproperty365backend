-- 0067: directory headings (API 0.66.1).
--
-- The directory of agents is headed "Independent Agents" (the role itself is
-- still "Estate Agent"), and Property Managers come before Property
-- Developers. The kind codes, which are URL slugs, are unchanged.
--
-- Safe on a database with data: two labels' worth of reference rows.

UPDATE reference_items SET label = 'Independent Agents', updated_at = now() WHERE set_code = 'directory_kinds' AND code = 'agents';
UPDATE reference_items SET sort_order = 30, updated_at = now() WHERE set_code = 'directory_kinds' AND code = 'property-managers';
UPDATE reference_items SET sort_order = 40, updated_at = now() WHERE set_code = 'directory_kinds' AND code = 'developers';
