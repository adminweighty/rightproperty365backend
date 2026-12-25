package devseed

import "rightproperty365.com/backend/internal/modules/reference"

// ServiceCategory is one category of the Tradesmen directory with the
// services seeded under it (migration 0069). Both levels are reference rows
// an administrator can relabel, reorder, add to and deactivate afterwards:
// this list is only the starting point.
type ServiceCategory struct {
	Code, Label, Description string
	// Services are (code, label) pairs.
	Services [][2]string
}

// ServiceCatalogue returns the seeded categories and services, in order.
// The seven services that existed before 0069 as flat "trades" keep their
// codes: plumbing, electrical, solar-power, boreholes-and-water,
// legal-and-conveyancing, valuations and removals.
func ServiceCatalogue() []ServiceCategory {
	return []ServiceCategory{
		{"building-and-construction", "Building and Construction Services", "Builders and the trades that put a building up or alter it.",
			[][2]string{{"builders", "Builders"}, {"roofing", "Roofing"}, {"tiling", "Tiling"}, {"painting", "Painting"}, {"carpentry", "Carpentry"}, {"paving", "Paving"}}},
		{"security-services", "Security Services", "Alarms, cameras, fencing, gates and guarding.",
			[][2]string{{"alarm-systems", "Alarm systems"}, {"cctv", "CCTV"}, {"electric-fencing", "Electric fencing"}, {"gates-and-automation", "Gates and automation"}, {"security-guards", "Security guards"}}},
		{"interior-design", "Interior Design", "Designers and fitters of interiors.",
			[][2]string{{"interior-designers", "Interior designers"}, {"kitchen-fitting", "Kitchen fitting"}, {"curtains-and-blinds", "Curtains and blinds"}, {"flooring", "Flooring"}}},
		{"architects-and-surveyors", "Architects and Surveyors", "The professionals who design, measure and value property.",
			[][2]string{{"architects", "Architects"}, {"land-surveyors", "Land surveyors"}, {"quantity-surveyors", "Quantity surveyors"}, {"structural-engineers", "Structural engineers"}, {"valuations", "Valuations"}}},
		{"plumbing-services", "Plumbing Services", "Plumbers, geysers, drains, boreholes and water.",
			[][2]string{{"plumbing", "Plumbing"}, {"boreholes-and-water", "Boreholes and water"}, {"geysers", "Geysers"}, {"drain-cleaning", "Drain cleaning"}}},
		{"electrical-services", "Electrical Services", "Electricians, solar, backup power and cooling.",
			[][2]string{{"electrical", "Electrical"}, {"solar-power", "Solar power"}, {"generators-and-inverters", "Generators and inverters"}, {"air-conditioning", "Air conditioning"}}},
		{"property-maintenance", "Property Maintenance", "Repairs, upkeep and moving.",
			[][2]string{{"handyman", "Handyman"}, {"pest-control", "Pest control"}, {"pool-maintenance", "Pool maintenance"}, {"removals", "Removals"}}},
		{"landscaping-and-gardening", "Landscaping and Gardening", "Gardens, grounds and trees.",
			[][2]string{{"landscaping", "Landscaping"}, {"garden-maintenance", "Garden maintenance"}, {"tree-felling", "Tree felling"}, {"irrigation", "Irrigation"}}},
		{"cleaning-services", "Cleaning Services", "Cleaning of homes and business premises.",
			[][2]string{{"domestic-cleaning", "Domestic cleaning"}, {"office-cleaning", "Office cleaning"}, {"carpet-cleaning", "Carpet cleaning"}, {"waste-removal", "Waste removal"}}},
		{"legal-and-professional", "Legal and Professional Services", "Conveyancing and the other professional services around a property.",
			[][2]string{{"legal-and-conveyancing", "Legal and conveyancing"}}},
		{OtherServicesCategory, "Other Services", "Services that fit no other category.", nil},
	}
}

// OtherServicesCategory is where 0069 puts a service that had no category
// (one an administrator added before the categories existed).
const OtherServicesCategory = "other-services"

// addServiceCatalogue adds the categories and gives every service its
// category (parent_code). Services derived from the sample profiles keep
// their place; the seeded ones follow.
func addServiceCatalogue(sets map[string][]reference.Item) {
	parent, order := map[string]string{}, 0
	var categories []reference.Item
	have := map[string]bool{}
	for _, it := range sets[reference.SetServiceTrades] {
		have[it.Code] = true
	}
	for i, c := range ServiceCatalogue() {
		categories = append(categories, reference.Item{Code: c.Code, Label: c.Label, Description: str(c.Description), SortOrder: (i + 1) * 10, Active: true})
		for _, s := range c.Services {
			parent[s[0]] = c.Code
			if !have[s[0]] {
				order += 10
				sets[reference.SetServiceTrades] = append(sets[reference.SetServiceTrades], reference.Item{Code: s[0], Label: s[1], SortOrder: 100 + order, Active: true})
			}
		}
	}
	sets[reference.SetServiceCategories] = categories
	for i, it := range sets[reference.SetServiceTrades] {
		code, ok := parent[it.Code]
		if !ok {
			code = OtherServicesCategory
		}
		sets[reference.SetServiceTrades][i].ParentCode = str(code)
	}
}
