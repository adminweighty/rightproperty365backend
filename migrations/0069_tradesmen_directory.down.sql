-- 0069 down: the flat trades and the headings of 0010. Services added by
-- 0069 stay as rows (a profile may use one); they lose their category.
DROP TABLE IF EXISTS tradesman_listing_services;
DROP TABLE IF EXISTS tradesman_listings;
UPDATE reference_items SET label = 'Hosts and Venues', singular_label = 'Host', description = 'Short-stay hosts and owners of showrooms and venues for hire.', updated_at = now() WHERE set_code = 'directory_kinds' AND code = 'hosts';
UPDATE reference_items SET label = 'Property Services', singular_label = 'Property Service Provider', description = 'Plumbers, electricians, solar installers, borehole drillers, conveyancers, valuers and movers.', updated_at = now() WHERE set_code = 'directory_kinds' AND code = 'service-providers';
UPDATE reference_items SET parent_code = NULL WHERE set_code = 'service_trades';
DELETE FROM reference_items WHERE set_code = 'service_categories';
ALTER TABLE reference_items DROP CONSTRAINT IF EXISTS reference_items_set_check;
ALTER TABLE reference_items ADD CONSTRAINT reference_items_set_check CHECK (set_code IN (
        'deal_types', 'property_categories', 'property_types', 'request_types', 'contact_methods',
        'account_roles', 'directory_kinds', 'service_trades', 'regions', 'cities', 'suburbs', 'listing_features',
        'onboarding_documents', 'organisation_kinds', 'price_periods', 'contact_types', 'contact_sources',
        'maintenance_categories', 'maintenance_priorities', 'inspection_checklist_templates',
        'development_amenities'));
