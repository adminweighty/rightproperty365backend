-- 0069: Tradesmen directory, Hosts apart from venues (API 0.68.0).
--
--   * reference_items gains the set service_categories. A service (a
--     service_trades row, the old flat "trades") names its category in
--     parent_code. Both levels are administered like every other set.
--   * Every existing service gets a category: the seven seeded ones by name,
--     anything an administrator added since under "Other Services". No code
--     changes, so every provider keeps its trade.
--   * tradesman_listings: a directory profile that opted in to the Tradesmen
--     directory, and the services it offers. Every existing service-provider
--     profile is listed with its trade, so nobody disappears.
--   * Directory headings: "Tradesmen" (was "Property Services") and "Hosts"
--     (was "Hosts and Venues"). The kind codes, which are URL slugs, stay.
--
-- Safe on a database with data: new rows and tables, labels, and a parent
-- for rows that had none.

ALTER TABLE reference_items DROP CONSTRAINT IF EXISTS reference_items_set_check;
ALTER TABLE reference_items ADD CONSTRAINT reference_items_set_check CHECK (set_code IN (
        'deal_types', 'property_categories', 'property_types', 'request_types', 'contact_methods',
        'account_roles', 'directory_kinds', 'service_trades', 'regions', 'cities', 'suburbs', 'listing_features',
        'onboarding_documents', 'organisation_kinds', 'price_periods', 'contact_types', 'contact_sources',
        'maintenance_categories', 'maintenance_priorities', 'inspection_checklist_templates',
        'development_amenities', 'service_categories'));

INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_categories', 'building-and-construction', 'Building and Construction Services', 'Builders and the trades that put a building up or alter it.', 10, NULL, NULL) ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_categories', 'security-services', 'Security Services', 'Alarms, cameras, fencing, gates and guarding.', 20, NULL, NULL) ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_categories', 'interior-design', 'Interior Design', 'Designers and fitters of interiors.', 30, NULL, NULL) ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_categories', 'architects-and-surveyors', 'Architects and Surveyors', 'The professionals who design, measure and value property.', 40, NULL, NULL) ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_categories', 'plumbing-services', 'Plumbing Services', 'Plumbers, geysers, drains, boreholes and water.', 50, NULL, NULL) ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_categories', 'electrical-services', 'Electrical Services', 'Electricians, solar, backup power and cooling.', 60, NULL, NULL) ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_categories', 'property-maintenance', 'Property Maintenance', 'Repairs, upkeep and moving.', 70, NULL, NULL) ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_categories', 'landscaping-and-gardening', 'Landscaping and Gardening', 'Gardens, grounds and trees.', 80, NULL, NULL) ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_categories', 'cleaning-services', 'Cleaning Services', 'Cleaning of homes and business premises.', 90, NULL, NULL) ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_categories', 'legal-and-professional', 'Legal and Professional Services', 'Conveyancing and the other professional services around a property.', 100, NULL, NULL) ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_categories', 'other-services', 'Other Services', 'Services that fit no other category.', 110, NULL, NULL) ON CONFLICT (set_code, code) DO NOTHING;

INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_trades', 'builders', 'Builders', NULL, 110, NULL, 'building-and-construction') ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_trades', 'roofing', 'Roofing', NULL, 120, NULL, 'building-and-construction') ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_trades', 'tiling', 'Tiling', NULL, 130, NULL, 'building-and-construction') ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_trades', 'painting', 'Painting', NULL, 140, NULL, 'building-and-construction') ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_trades', 'carpentry', 'Carpentry', NULL, 150, NULL, 'building-and-construction') ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_trades', 'paving', 'Paving', NULL, 160, NULL, 'building-and-construction') ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_trades', 'alarm-systems', 'Alarm systems', NULL, 170, NULL, 'security-services') ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_trades', 'cctv', 'CCTV', NULL, 180, NULL, 'security-services') ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_trades', 'electric-fencing', 'Electric fencing', NULL, 190, NULL, 'security-services') ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_trades', 'gates-and-automation', 'Gates and automation', NULL, 200, NULL, 'security-services') ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_trades', 'security-guards', 'Security guards', NULL, 210, NULL, 'security-services') ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_trades', 'interior-designers', 'Interior designers', NULL, 220, NULL, 'interior-design') ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_trades', 'kitchen-fitting', 'Kitchen fitting', NULL, 230, NULL, 'interior-design') ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_trades', 'curtains-and-blinds', 'Curtains and blinds', NULL, 240, NULL, 'interior-design') ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_trades', 'flooring', 'Flooring', NULL, 250, NULL, 'interior-design') ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_trades', 'architects', 'Architects', NULL, 260, NULL, 'architects-and-surveyors') ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_trades', 'land-surveyors', 'Land surveyors', NULL, 270, NULL, 'architects-and-surveyors') ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_trades', 'quantity-surveyors', 'Quantity surveyors', NULL, 280, NULL, 'architects-and-surveyors') ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_trades', 'structural-engineers', 'Structural engineers', NULL, 290, NULL, 'architects-and-surveyors') ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_trades', 'geysers', 'Geysers', NULL, 300, NULL, 'plumbing-services') ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_trades', 'drain-cleaning', 'Drain cleaning', NULL, 310, NULL, 'plumbing-services') ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_trades', 'generators-and-inverters', 'Generators and inverters', NULL, 320, NULL, 'electrical-services') ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_trades', 'air-conditioning', 'Air conditioning', NULL, 330, NULL, 'electrical-services') ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_trades', 'handyman', 'Handyman', NULL, 340, NULL, 'property-maintenance') ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_trades', 'pest-control', 'Pest control', NULL, 350, NULL, 'property-maintenance') ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_trades', 'pool-maintenance', 'Pool maintenance', NULL, 360, NULL, 'property-maintenance') ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_trades', 'landscaping', 'Landscaping', NULL, 370, NULL, 'landscaping-and-gardening') ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_trades', 'garden-maintenance', 'Garden maintenance', NULL, 380, NULL, 'landscaping-and-gardening') ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_trades', 'tree-felling', 'Tree felling', NULL, 390, NULL, 'landscaping-and-gardening') ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_trades', 'irrigation', 'Irrigation', NULL, 400, NULL, 'landscaping-and-gardening') ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_trades', 'domestic-cleaning', 'Domestic cleaning', NULL, 410, NULL, 'cleaning-services') ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_trades', 'office-cleaning', 'Office cleaning', NULL, 420, NULL, 'cleaning-services') ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_trades', 'carpet-cleaning', 'Carpet cleaning', NULL, 430, NULL, 'cleaning-services') ON CONFLICT (set_code, code) DO NOTHING;
INSERT INTO reference_items (set_code, code, label, description, sort_order, market_id, parent_code) VALUES ('service_trades', 'waste-removal', 'Waste removal', NULL, 440, NULL, 'cleaning-services') ON CONFLICT (set_code, code) DO NOTHING;

UPDATE reference_items SET parent_code = 'building-and-construction', updated_at = now() WHERE set_code = 'service_trades' AND parent_code IS NULL AND code IN ('builders', 'roofing', 'tiling', 'painting', 'carpentry', 'paving');
UPDATE reference_items SET parent_code = 'security-services', updated_at = now() WHERE set_code = 'service_trades' AND parent_code IS NULL AND code IN ('alarm-systems', 'cctv', 'electric-fencing', 'gates-and-automation', 'security-guards');
UPDATE reference_items SET parent_code = 'interior-design', updated_at = now() WHERE set_code = 'service_trades' AND parent_code IS NULL AND code IN ('interior-designers', 'kitchen-fitting', 'curtains-and-blinds', 'flooring');
UPDATE reference_items SET parent_code = 'architects-and-surveyors', updated_at = now() WHERE set_code = 'service_trades' AND parent_code IS NULL AND code IN ('architects', 'land-surveyors', 'quantity-surveyors', 'structural-engineers', 'valuations');
UPDATE reference_items SET parent_code = 'plumbing-services', updated_at = now() WHERE set_code = 'service_trades' AND parent_code IS NULL AND code IN ('plumbing', 'boreholes-and-water', 'geysers', 'drain-cleaning');
UPDATE reference_items SET parent_code = 'electrical-services', updated_at = now() WHERE set_code = 'service_trades' AND parent_code IS NULL AND code IN ('electrical', 'solar-power', 'generators-and-inverters', 'air-conditioning');
UPDATE reference_items SET parent_code = 'property-maintenance', updated_at = now() WHERE set_code = 'service_trades' AND parent_code IS NULL AND code IN ('handyman', 'pest-control', 'pool-maintenance', 'removals');
UPDATE reference_items SET parent_code = 'landscaping-and-gardening', updated_at = now() WHERE set_code = 'service_trades' AND parent_code IS NULL AND code IN ('landscaping', 'garden-maintenance', 'tree-felling', 'irrigation');
UPDATE reference_items SET parent_code = 'cleaning-services', updated_at = now() WHERE set_code = 'service_trades' AND parent_code IS NULL AND code IN ('domestic-cleaning', 'office-cleaning', 'carpet-cleaning', 'waste-removal');
UPDATE reference_items SET parent_code = 'legal-and-professional', updated_at = now() WHERE set_code = 'service_trades' AND parent_code IS NULL AND code IN ('legal-and-conveyancing');
UPDATE reference_items SET parent_code = 'other-services', updated_at = now() WHERE set_code = 'service_trades' AND parent_code IS NULL;

UPDATE reference_items SET label = 'Hosts', singular_label = 'Host', description = 'People and businesses who host short stays.', updated_at = now() WHERE set_code = 'directory_kinds' AND code = 'hosts';
UPDATE reference_items SET label = 'Tradesmen', singular_label = 'Tradesman', description = 'Builders, plumbers, electricians, security, cleaners and the other services a property needs.', updated_at = now() WHERE set_code = 'directory_kinds' AND code = 'service-providers';

-- A profile that is listed in the Tradesmen directory. One row per public
-- profile, so a business is never listed twice. WITHDRAWN keeps the
-- selection for the day the business opts in again.
CREATE TABLE tradesman_listings (
    profile_id  uuid PRIMARY KEY REFERENCES directory_profiles (id),
    status      text NOT NULL CONSTRAINT tradesman_listings_status_check CHECK (status IN ('LISTED', 'WITHDRAWN')),
    -- Who opted in or last changed it (no foreign key: an account can be erased).
    changed_by  uuid,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now()
);

-- The services a listing offers: service_trades codes. A deactivated service
-- stays here and is simply not shown.
CREATE TABLE tradesman_listing_services (
    profile_id   uuid NOT NULL REFERENCES tradesman_listings (profile_id) ON DELETE CASCADE,
    service_code text NOT NULL CONSTRAINT tradesman_listing_services_code_length CHECK (char_length(service_code) BETWEEN 1 AND 80),
    PRIMARY KEY (profile_id, service_code)
);
CREATE INDEX tradesman_listing_services_code_idx ON tradesman_listing_services (service_code);

INSERT INTO tradesman_listings (profile_id, status)
SELECT id, 'LISTED' FROM directory_profiles WHERE kind = 'service-providers';
INSERT INTO tradesman_listing_services (profile_id, service_code)
SELECT id, trade_code FROM directory_profiles WHERE kind = 'service-providers' AND trade_code IS NOT NULL AND trade_code <> '';
