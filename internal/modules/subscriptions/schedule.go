package subscriptions

// The fees and pricing schedule (API 0.70.0): every priced line of
// "RightProperty365 - Fees & Pricing Schedule" (3 December 2026) as a plan.
// LoadSchedule writes it: a plan is found by its code, so loading again
// changes the plans in place and never makes a second copy.
//
// All fees are in US dollars and paid in advance. Nothing here takes money:
// a request is an invoice, and it starts only when an administrator records
// the payment (Approve).

import (
	"context"
	"fmt"
	"net/http"

	"rightproperty365.com/backend/internal/modules/identity"
	"rightproperty365.com/backend/internal/platform/auth"
	"rightproperty365.com/backend/internal/platform/httpx"
)

// ScheduleVersion names the schedule LoadSchedule writes.
const ScheduleVersion = "2026-12-03"

// FoundingAgentDeadline is the last day the Founding Agent offer is taken.
const FoundingAgentDeadline = "2026-12-30"

// ScheduleItem is one line of the schedule.
type ScheduleItem struct {
	Code, Name, Description string
	Category, Kind          string
	Roles                   []string
	Unit                    string
	Min, Max                int // Max 0: no upper limit
	Prices                  []Price
	Benefits                []string
	OfferEndsOn             string
}

func cents(c int) string { return fmt.Sprintf("%d.%02d", c/100, c%100) }

func usd(period string, c int) Price {
	return Price{CurrencyCode: FallbackCurrency, Period: period, Amount: cents(c)}
}

// rolling is a monthly fee on a rolling 1, 2 or 3-month registration: 5% off
// for 2 months paid in advance, 10% off for 3.
func rolling(monthlyCents int) []Price {
	return []Price{usd(PeriodMonthly, monthlyCents), usd(PeriodTwoMonths, monthlyCents*2*95/100), usd(PeriodQuarterly, monthlyCents*3*90/100)}
}

// annual is a monthly fee with a year for the price of 10 months.
func annual(monthlyCents int) []Price {
	return []Price{usd(PeriodMonthly, monthlyCents), usd(PeriodYearly, monthlyCents*10)}
}

func oneOff(c int) []Price { return []Price{usd(PeriodOneOff, c)} }

var (
	agentRoles = []string{identity.AccountRoleAgent, identity.AccountRoleSalesAgent, identity.AccountRoleLettingsAgent,
		identity.AccountRolePropertyManager, identity.AccountRoleAgencyOwner, identity.AccountRoleAgencyAdmin, identity.AccountRoleAgencyStaff,
		identity.AccountRoleDeveloper}
	ownerRoles        = []string{identity.AccountRoleLandlord, identity.AccountRolePrivateSeller}
	seekerRoles       = []string{identity.AccountRoleConsumer, identity.AccountRoleTenant}
	tradeRoles        = []string{identity.AccountRoleServiceProvider}
	managerRoles      = []string{identity.AccountRolePropertyManager}
	professionalRoles = []string{identity.AccountRoleSolicitor, identity.AccountRoleServiceProvider}
	hostRoles         = []string{identity.AccountRoleHost}
)

func joined(lists ...[]string) []string {
	out := []string{}
	for _, l := range lists {
		for _, r := range l {
			dup := false
			for _, have := range out {
				dup = dup || have == r
			}
			if !dup {
				out = append(out, r)
			}
		}
	}
	return out
}

const perProperty = "Charged per property, per 30-day period, on a rolling 1, 2 or 3-month registration. 5% off for 2 months paid in advance, 10% off for 3."

// Schedule returns the fees schedule, in the order it is shown.
func Schedule() []ScheduleItem {
	listers := joined(agentRoles, ownerRoles)
	checkers := joined(ownerRoles, agentRoles)
	advertisers := ProfessionalRoles()
	return []ScheduleItem{
		// Founding Agent introductory offer.
		{Code: "FOUNDING_AGENT", Name: "Founding Agent", Category: CategoryListings, Kind: KindAny, Roles: agentRoles, Unit: "property", Min: 15,
			Description: "The lowest rate on the platform, for agents who register before 30 December 2026: $8 per property per month, at least 15 properties, for a 3-month term. The rate is locked for the term. Afterwards the account moves to the standard tier that matches its monthly volume. A month with fewer than 15 properties listed is billed at the standard tier rate.",
			Prices:      []Price{usd(PeriodQuarterly, 2400)}, OfferEndsOn: FoundingAgentDeadline,
			Benefits: []string{"Verified Founding Agent badge", "1 social media spotlight per month", "Standard listing, up to 8 photos"}},

		// Estate agencies and independent agents.
		{Code: "AGENT_INDEPENDENT_STARTER", Name: "Independent Starter", Category: CategoryListings, Kind: KindAny, Roles: agentRoles, Unit: "property", Min: 1, Max: 4,
			Description: "1 to 4 properties a month at $15 each. " + perProperty, Prices: rolling(1500),
			Benefits: []string{"Verified agent profile", "Up to 8 photos per listing"}},
		{Code: "AGENT_INDEPENDENT_PLUS", Name: "Independent Plus", Category: CategoryListings, Kind: KindAny, Roles: agentRoles, Unit: "property", Min: 5, Max: 14,
			Description: "5 to 14 properties a month at $13 each. " + perProperty, Prices: rolling(1300),
			Benefits: []string{"Everything in Independent Starter", "Enquiry tracking dashboard"}},
		{Code: "AGENT_AGENCY_GROWTH", Name: "Agency Growth", Category: CategoryListings, Kind: KindAny, Roles: agentRoles, Unit: "property", Min: 15, Max: 29,
			Description: "15 to 29 properties a month at $11 each. " + perProperty, Prices: rolling(1100),
			Benefits: []string{"Everything in Independent Plus", "Agency page with staff logins"}},
		{Code: "AGENT_AGENCY_PRO", Name: "Agency Pro", Category: CategoryListings, Kind: KindAny, Roles: agentRoles, Unit: "property", Min: 30, Max: 59,
			Description: "30 to 59 properties a month at $10 each. " + perProperty, Prices: rolling(1000),
			Benefits: []string{"Everything in Agency Growth", "1 social media spotlight per month", "10% off due-diligence checks"}},
		{Code: "AGENT_AGENCY_PREMIER", Name: "Agency Premier", Category: CategoryListings, Kind: KindAny, Roles: agentRoles, Unit: "property", Min: 60,
			Description: "60 or more properties a month at $9 each. " + perProperty, Prices: rolling(900),
			Benefits: []string{"Everything in Agency Pro", "2 social media spotlights per month", "\"Sponsored\" directory badge", "10% off due-diligence checks"}},

		// Landlords and private sellers.
		{Code: "OWNER_SINGLE_LET", Name: "Single Owner, to let", Category: CategoryListings, Kind: KindAny, Roles: ownerRoles, Unit: "property", Min: 1, Max: 1,
			Description: "One property to let at $15 a month. " + perProperty, Prices: rolling(1500),
			Benefits: []string{"Owner verification", "Up to 8 photos", "Enquiry inbox"}},
		{Code: "OWNER_SINGLE_SALE", Name: "Single Owner, for sale", Category: CategoryListings, Kind: KindAny, Roles: ownerRoles, Unit: "property", Min: 1, Max: 1,
			Description: "One property for sale at $20 a month. " + perProperty, Prices: rolling(2000),
			Benefits: []string{"Owner verification", "Up to 8 photos", "Enquiry inbox"}},
		{Code: "OWNER_SMALL_LET", Name: "Small Portfolio, to let", Category: CategoryListings, Kind: KindAny, Roles: ownerRoles, Unit: "property", Min: 2, Max: 5,
			Description: "2 to 5 properties to let at $13 each a month. " + perProperty, Prices: rolling(1300),
			Benefits: []string{"Everything in Single Owner", "Portfolio dashboard"}},
		{Code: "OWNER_SMALL_SALE", Name: "Small Portfolio, for sale", Category: CategoryListings, Kind: KindAny, Roles: ownerRoles, Unit: "property", Min: 2, Max: 5,
			Description: "2 to 5 properties for sale at $18 each a month. " + perProperty, Prices: rolling(1800),
			Benefits: []string{"Everything in Single Owner", "Portfolio dashboard"}},
		{Code: "OWNER_GROWING_LET", Name: "Growing Portfolio, to let", Category: CategoryListings, Kind: KindAny, Roles: ownerRoles, Unit: "property", Min: 6, Max: 14,
			Description: "6 to 14 properties to let at $12 each a month. " + perProperty, Prices: rolling(1200),
			Benefits: []string{"Everything in Small Portfolio", "1 social media spotlight per month"}},
		{Code: "OWNER_GROWING_SALE", Name: "Growing Portfolio, for sale", Category: CategoryListings, Kind: KindAny, Roles: ownerRoles, Unit: "property", Min: 6, Max: 14,
			Description: "6 to 14 properties for sale at $15 each a month. " + perProperty, Prices: rolling(1500),
			Benefits: []string{"Everything in Small Portfolio", "1 social media spotlight per month"}},
		{Code: "OWNER_LARGE", Name: "Large Portfolio", Category: CategoryListings, Kind: KindAny, Roles: ownerRoles, Unit: "property", Min: 15,
			Description: "Owners with 15 or more properties pay the Agency Growth rate: $11 each a month. " + perProperty, Prices: rolling(1100),
			Benefits: []string{"Everything in Growing Portfolio", "Agency page with staff logins"}},
		{Code: "OWNER_ROOMS", Name: "Rooms in a shared house", Category: CategoryListings, Kind: KindAny, Roles: listers, Unit: "room", Min: 1,
			Description: "Rooms in a shared house at $10 per room a month. " + perProperty, Prices: rolling(1000),
			Benefits: []string{"Owner verification", "Up to 8 photos", "Enquiry inbox"}},

		// Hosts, developers and venues.
		{Code: "HOST_SHORT_STAY", Name: "Short-stay or recovery-stay host", Category: CategoryHosting, Kind: KindAny, Roles: joined(hostRoles, listers), Unit: "property", Min: 1,
			Description: "$15 per property a month.", Prices: rolling(1500), Benefits: []string{"Calendar of availability", "Up to 8 photos"}},
		{Code: "HOST_VENUE", Name: "Venue or event space", Category: CategoryHosting, Kind: KindAny, Roles: joined(hostRoles, listers), Unit: "venue", Min: 1,
			Description: "$25 per venue a month.", Prices: rolling(2500), Benefits: []string{"Venue profile", "Capacity and facilities"}},
		{Code: "HOST_OFFICE_LET", Name: "Office-let", Category: CategoryHosting, Kind: KindAny, Roles: joined(hostRoles, listers), Unit: "property", Min: 1,
			Description: "Homes or spaces let as offices: $20 per property a month.", Prices: rolling(2000), Benefits: []string{"Listed in the commercial search"}},
		{Code: "DEVELOPMENT_SHOWCASE", Name: "New development showcase", Category: CategoryHosting, Kind: KindAny, Roles: agentRoles,
			Description: "$150 per development a month, for up to 20 units. Extra units are $5 each a month (Extra development unit).", Prices: []Price{usd(PeriodMonthly, 15000)},
			Benefits: []string{"Development page", "Unit table", "Developer profile", "1 social media spotlight per month"}},
		{Code: "DEVELOPMENT_EXTRA_UNIT", Name: "Extra development unit", Category: CategoryHosting, Kind: KindAny, Roles: agentRoles, Unit: "unit", Min: 1,
			Description: "Each unit above the 20 a development showcase includes: $5 per unit a month.", Prices: []Price{usd(PeriodMonthly, 500)}, Benefits: []string{}},

		// Tradesmen and property service providers.
		{Code: "TRADE_BASIC", Name: "Tradesman Basic Listing", Category: CategoryDirectory, Kind: KindAny, Roles: tradeRoles,
			Description: "$10 a month, or $100 for a year (12 months for the price of 10).", Prices: annual(1000),
			Benefits: []string{"Verified profile", "1 service category", "Contact button", "3 work photos"}},
		{Code: "TRADE_STANDARD", Name: "Tradesman Standard", Category: CategoryDirectory, Kind: KindAny, Roles: tradeRoles,
			Description: "$20 a month, or $200 for a year (12 months for the price of 10).", Prices: annual(2000),
			Benefits: []string{"Up to 3 categories and 3 service areas", "12-photo gallery", "Customer reviews"}},
		{Code: "TRADE_PREMIUM", Name: "Tradesman Premium", Category: CategoryDirectory, Kind: KindAny, Roles: tradeRoles,
			Description: "$35 a month, or $350 for a year (12 months for the price of 10).", Prices: annual(3500),
			Benefits: []string{"Top-of-category placement", "\"Featured Trade\" badge", "1 social media spotlight per quarter"}},
		{Code: "TRADE_PARTNER", Name: "Trade Partner", Category: CategoryDirectory, Kind: KindAny, Roles: tradeRoles,
			Description: "$60 a month, or $600 for a year (12 months for the price of 10).", Prices: annual(6000),
			Benefits: []string{"All Premium features", "Listed as recommended provider on matching property pages"}},

		// Property managers.
		{Code: "MANAGER_PROFILE", Name: "Property Manager Profile", Category: CategoryDirectory, Kind: KindAny, Roles: managerRoles,
			Description: "$30 a month, or $300 for a year. Properties listed for let or sale are billed at the agent rates.", Prices: annual(3000),
			Benefits: []string{"Verified firm profile", "Services and areas covered", "Enquiry form"}},
		{Code: "MANAGER_FEATURED", Name: "Property Manager Featured", Category: CategoryDirectory, Kind: KindAny, Roles: managerRoles,
			Description: "$60 a month, or $600 for a year. Properties listed for let or sale are billed at the agent rates.", Prices: annual(6000),
			Benefits: []string{"Top of the property-manager directory", "\"Featured\" badge", "Landlord-lead form"}},
		{Code: "MANAGER_PREMIER", Name: "Property Manager Premier", Category: CategoryDirectory, Kind: KindAny, Roles: managerRoles,
			Description: "$120 a month, or $1,200 for a year. Properties listed for let or sale are billed at the agent rates.", Prices: annual(12000),
			Benefits: []string{"All Featured benefits", "\"Sponsored\" badge", "Banner on landlord pages", "1 social media spotlight per month"}},

		// Solicitors, conveyancers and other professionals.
		{Code: "PROFESSIONAL_DIRECTORY", Name: "Professional Directory Listing", Category: CategoryDirectory, Kind: KindAny, Roles: professionalRoles,
			Description: "For solicitors, conveyancers, valuers, surveyors, architects, engineers and mortgage advisers: $25 a month, or $250 for a year.", Prices: annual(2500),
			Benefits: []string{"Verified profile", "Practising-certificate check", "Contact details"}},
		{Code: "PROFESSIONAL_FEATURED", Name: "Featured Professional", Category: CategoryDirectory, Kind: KindAny, Roles: professionalRoles,
			Description: "$50 a month, or $500 for a year.", Prices: annual(5000),
			Benefits: []string{"Top of category", "\"Featured\" badge", "Profile on buyer and seller guides"}},
		{Code: "PROFESSIONAL_PANEL", Name: "Preferred Panel", Category: CategoryDirectory, Kind: KindAny, Roles: professionalRoles,
			Description: "$150 a month, or $1,500 for a year. Panel membership is a flat advertising fee, not a per-referral commission.", Prices: annual(15000),
			Benefits: []string{"Named on the conveyancing or valuation panel shown to buyers at enquiry stage", "\"Sponsored\" badge", "1 social media spotlight per month"}},

		// Property seekers. Browsing, saving listings and 3 enquiries a month are free.
		{Code: "SEEKER_FORTNIGHTLY_PLUS", Name: "Fortnightly Plus", Category: CategorySeeker, Kind: KindIndividual, Roles: seekerRoles,
			Description: "$14 per 2 weeks.", Prices: []Price{usd(PeriodFortnightly, 1400)},
			Benefits: []string{"Unlimited enquiries", "Instant new-listing alerts", "\"Early Bird\" access to new listings 48 hours before free users", "Verified-seeker badge"}},
		{Code: "SEEKER_MONTHLY_PLUS", Name: "Monthly Plus", Category: CategorySeeker, Kind: KindIndividual, Roles: seekerRoles,
			Description: "$25 a month.", Prices: []Price{usd(PeriodMonthly, 2500)}, Benefits: []string{"Everything in Fortnightly Plus"}},
		{Code: "SEEKER_DIASPORA_PREMIUM", Name: "Diaspora Premium", Category: CategorySeeker, Kind: KindIndividual, Roles: seekerRoles,
			Description: "$45 a month.", Prices: []Price{usd(PeriodMonthly, 4500)},
			Benefits: []string{"Everything in Monthly Plus", "Virtual viewing coordination (video call with the advertiser)", "A shortlist call with our team"}},
		{Code: "SEEKER_REQUEST_AD", Name: "Seeker Request Ad", Category: CategorySeeker, Kind: KindIndividual, Roles: seekerRoles,
			Description: "$10 per 30 days.", Prices: oneOff(1000), Benefits: []string{"A \"wanted\" ad that agents and landlords can answer"}},

		// Due diligence and verification checks. Information only: not a legal opinion or a valuation.
		{Code: "CHECK_VETTING", Name: "Vetting service (via FCB)", Category: CategoryCheck, Kind: KindAny, Roles: checkers, Unit: "person", Min: 1,
			Description: "$45 per person, run through the Financial Clearing Bureau. The applicant's signed consent is required.", Prices: oneOff(4500),
			Benefits: []string{"FCB credit report and status on the applicant"}},
		{Code: "CHECK_TENANT_REFERENCE", Name: "Tenant reference check", Category: CategoryCheck, Kind: KindAny, Roles: checkers, Unit: "person", Min: 1,
			Description: "$25 per person.", Prices: oneOff(2500), Benefits: []string{"Employer and previous-landlord references", "ID match"}},
		{Code: "CHECK_TENANT_BUNDLE", Name: "Tenant Screening Bundle", Category: CategoryCheck, Kind: KindAny, Roles: checkers, Unit: "person", Min: 1,
			Description: "$60 per person (saves $10).", Prices: oneOff(6000), Benefits: []string{"Vetting service", "Reference check", "ID check"}},
		{Code: "CHECK_COMPANY", Name: "Company and director check", Category: CategoryCheck, Kind: KindAny, Roles: checkers, Unit: "company", Min: 1,
			Description: "$50 per company.", Prices: oneOff(5000), Benefits: []string{"FCB director report", "Company registration check"}},
		{Code: "CHECK_OWNER_MANDATE", Name: "Owner and mandate verification", Category: CategoryCheck, Kind: KindIndividual, Roles: seekerRoles, Unit: "property", Min: 1,
			Description: "$35 per property.", Prices: oneOff(3500), Benefits: []string{"Confirms the advertiser holds title or a written mandate from the owner"}},
		{Code: "CHECK_TITLE_DEED", Name: "Title deed search", Category: CategoryCheck, Kind: KindIndividual, Roles: seekerRoles, Unit: "property", Min: 1,
			Description: "$40 per property. Deeds Office costs are charged on top.", Prices: oneOff(4000),
			Benefits: []string{"Search at the Deeds Registry, done through a panel conveyancer"}},
		{Code: "CHECK_VISIT_CITY", Name: "Property verification visit (Harare, Bulawayo)", Category: CategoryCheck, Kind: KindIndividual, Roles: seekerRoles, Unit: "property", Min: 1,
			Description: "$50 per property in Harare or Bulawayo.", Prices: oneOff(5000),
			Benefits: []string{"In-house visit: the property exists and matches the listing", "Photos and a short report"}},
		{Code: "CHECK_VISIT_ELSEWHERE", Name: "Property verification visit (elsewhere)", Category: CategoryCheck, Kind: KindIndividual, Roles: seekerRoles, Unit: "property", Min: 1,
			Description: "$75 per property outside Harare and Bulawayo. Travel is charged on top.", Prices: oneOff(7500),
			Benefits: []string{"In-house visit: the property exists and matches the listing", "Photos and a short report"}},
		{Code: "CHECK_DIASPORA_PACK", Name: "Diaspora Buyer Pack", Category: CategoryCheck, Kind: KindIndividual, Roles: seekerRoles, Unit: "property", Min: 1,
			Description: "$150 per property, for buyers abroad.", Prices: oneOff(15000),
			Benefits: []string{"Owner verification", "Title search", "Verification visit", "Live video walk-through"}},

		// Social media spotlighting and featured add-ons.
		{Code: "ADDON_SPOTLIGHT", Name: "Extra social media spotlight", Category: CategoryAddon, Kind: KindAny, Roles: advertisers, Unit: "post", Min: 1,
			Description: "$15 per post.", Prices: oneOff(1500), Benefits: []string{"A single listing or profile post on RightProperty365 pages"}},
		{Code: "ADDON_SPOTLIGHT_BUNDLE", Name: "Spotlight Bundle", Category: CategoryAddon, Kind: KindAny, Roles: advertisers,
			Description: "$45 a month.", Prices: []Price{usd(PeriodMonthly, 4500)}, Benefits: []string{"4 extra spotlight posts (1 a week)"}},
		{Code: "ADDON_REEL", Name: "Reel or short video feature", Category: CategoryAddon, Kind: KindAny, Roles: advertisers, Unit: "video", Min: 1,
			Description: "$35 per video.", Prices: oneOff(3500), Benefits: []string{"A 30 to 60 second video post from supplied footage"}},
		{Code: "ADDON_FEATURED_LISTING", Name: "Featured listing (top of search)", Category: CategoryAddon, Kind: KindAny, Roles: advertisers, Unit: "listing", Min: 1,
			Description: "$10 per listing for 7 days.", Prices: []Price{usd(PeriodWeekly, 1000)}, Benefits: []string{"Pinned above standard results in its area"}},
		{Code: "ADDON_HOMES_OF_THE_WEEK", Name: "Featured Homes of the Week", Category: CategoryAddon, Kind: KindAny, Roles: advertisers, Unit: "listing", Min: 1,
			Description: "$20 per listing a week.", Prices: []Price{usd(PeriodWeekly, 2000)}, Benefits: []string{"Homepage slot; limited spaces"}},
		{Code: "ADDON_NEWSLETTER", Name: "Newsletter feature", Category: CategoryAddon, Kind: KindAny, Roles: advertisers, Unit: "listing", Min: 1,
			Description: "$20 per listing.", Prices: oneOff(2000), Benefits: []string{"Included in the seeker email alert"}},
		{Code: "ADDON_SPONSORED_PROFILE", Name: "Sponsored profile", Category: CategoryAddon, Kind: KindAny, Roles: advertisers,
			Description: "$50 a month.", Prices: []Price{usd(PeriodMonthly, 5000)}, Benefits: []string{"\"Sponsored\" badge", "Top of the directory category"}},
		{Code: "ADDON_PHOTO_SHOOT", Name: "Photo shoot (in-house)", Category: CategoryAddon, Kind: KindAny, Roles: advertisers, Unit: "shoot", Min: 1,
			Description: "$40. Harare and Bulawayo; a travel charge applies more than 15 km from base.", Prices: oneOff(4000), Benefits: []string{"8 edited photos"}},
		{Code: "ADDON_PHOTO_DRONE", Name: "Photo and drone shoot", Category: CategoryAddon, Kind: KindAny, Roles: advertisers, Unit: "shoot", Min: 1,
			Description: "$75. Harare and Bulawayo; a travel charge applies more than 15 km from base.", Prices: oneOff(7500), Benefits: []string{"8 photos", "4 aerial shots"}},
		{Code: "ADDON_PHOTO_DRONE_VIDEO", Name: "Photo, drone and video tour", Category: CategoryAddon, Kind: KindAny, Roles: advertisers, Unit: "shoot", Min: 1,
			Description: "$110. Harare and Bulawayo; a travel charge applies more than 15 km from base.", Prices: oneOff(11000),
			Benefits: []string{"8 photos", "4 aerial shots", "A 45-second video"}},
	}
}

func (it ScheduleItem) input(sort int) PlanInput {
	prices, benefits, roles := append([]Price{}, it.Prices...), append([]string{}, it.Benefits...), append([]string{}, it.Roles...)
	features := []Feature{}
	code, name, description, kind, category, unit, lo, hi, ends := it.Code, it.Name, it.Description, it.Kind, it.Category, it.Unit, max(it.Min, 1), it.Max, it.OfferEndsOn
	return PlanInput{Name: &name, Description: &description, SubscriberKind: &kind, EligibleRoles: &roles, Features: &features, Benefits: &benefits,
		Prices: &prices, SortOrder: &sort, Code: &code, Category: &category, UnitLabel: &unit, MinUnits: &lo, MaxUnits: &hi, OfferEndsOn: &ends}
}

// ScheduleResult says what LoadSchedule did.
type ScheduleResult struct {
	Version string `json:"version"`
	Created int    `json:"created"`
	Updated int    `json:"updated"`
	// Skipped are the codes of retired plans: a retired plan is not changed.
	Skipped []string `json:"skipped"`
	// Retired counts the plans without a code that were retired.
	Retired int `json:"retired"`
}

// LoadSchedule writes the fees schedule: each line creates its plan, or
// changes the ACTIVE plan that has its code. With retireOthers, every ACTIVE
// plan without a code (one made by hand) is retired; the subscriptions
// already taken on it run to their end.
func (s *Service) LoadSchedule(ctx context.Context, p *auth.Principal, retireOthers bool) (ScheduleResult, error) {
	out := ScheduleResult{Version: ScheduleVersion, Skipped: []string{}}
	all, err := s.d.Store.Plans(ctx, true)
	if err != nil {
		return out, err
	}
	byCode := map[string]Plan{}
	for _, plan := range all {
		// An ACTIVE plan wins over a retired one with the same code.
		if have, ok := byCode[plan.Code]; plan.Code != "" && (!ok || have.Status == PlanRetired) {
			byCode[plan.Code] = plan
		}
	}
	for i, it := range Schedule() {
		in := it.input((i + 1) * 10)
		have, ok := byCode[it.Code]
		switch {
		case !ok:
			if _, err := s.CreatePlan(ctx, p, in); err != nil {
				return out, fmt.Errorf("schedule %s: %w", it.Code, err)
			}
			out.Created++
		case have.Status == PlanRetired:
			out.Skipped = append(out.Skipped, it.Code)
		default:
			if _, err := s.UpdatePlan(ctx, p, have.ID, in); err != nil {
				return out, fmt.Errorf("schedule %s: %w", it.Code, err)
			}
			out.Updated++
		}
	}
	if retireOthers {
		for _, plan := range all {
			if plan.Code == "" && plan.Status == PlanActive {
				if _, err := s.RetirePlan(ctx, p, plan.ID); err != nil {
					return out, err
				}
				out.Retired++
			}
		}
	}
	return out, nil
}

// LoadSchedule handles POST /v1/admin/subscription-plans/schedule.
func (h *Handler) LoadSchedule(w http.ResponseWriter, r *http.Request) {
	p := principal(w, r)
	if p == nil {
		return
	}
	var in struct {
		RetireOthers bool `json:"retire_others"`
	}
	if !httpx.DecodeJSON(w, r, &in) {
		return
	}
	out, err := h.svc.LoadSchedule(r.Context(), p, in.RetireOthers)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	private(w)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"schedule": out})
}
