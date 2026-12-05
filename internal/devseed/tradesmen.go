package devseed

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"rightproperty365.com/backend/internal/modules/businessenquiries"
	"rightproperty365.com/backend/internal/modules/directory"
	"rightproperty365.com/backend/internal/modules/identity"
	"rightproperty365.com/backend/internal/platform/auth"
)

// This file fills the Tradesmen directory with sample data (API 0.68.0), so
// that every seeded category has providers and the opt-in flow can be tried
// from every side:
//
//   - one sample account of EVERY eligible account role (all but the seeker
//     roles CONSUMER and TENANT) is listed, with services of several
//     categories. The roles whose earlier sample account has no profile of
//     its own to list (a landlord, a seller, agency staff) get a second
//     account, tradesman.<role>@example.test, so that the earlier accounts
//     keep showing what they always showed;
//   - every sample service provider keeps its trade and gains more services;
//   - the accounts of TradesmenOptedOut are eligible and deliberately NOT
//     listed, to test opting in from nothing;
//   - the seekers (consumer@, tenant@) have nothing, to test the refusal.
//
// Like the rest of the sample data it is written by cmd/seed (development,
// or staging with the explicit opt-in) and the in-memory development API,
// never by a migration and never in production. A re-run puts every listing
// below back to the selection written here.

// Emails of the accounts added for the Tradesmen directory.
const (
	TradesmanSalesAgentEmail    = "tradesman.sales.agent@example.test"
	TradesmanLettingsAgentEmail = "tradesman.lettings.agent@example.test"
	TradesmanAgencyStaffEmail   = "tradesman.agency.staff@example.test"
	TradesmanLandlordEmail      = "tradesman.landlord@example.test"
	TradesmanSellerEmail        = "tradesman.seller@example.test"
	TradesmanAgencyAdminEmail   = "tradesman.agency.admin@example.test"
)

// TradesmanAgencyAdminID is the manager of Sample Realty, whose agency
// profile is listed.
var TradesmanAgencyAdminID = id("d606")

// TradesmanBusiness is the service business of a sample person with no
// public profile to list (a landlord, a seller, agency staff): the
// organisation the opt-in creates, with the person as its OWNER, and its
// service-providers profile. Fixed IDs (b6xx organisations, d6xx accounts,
// e6xx profiles), so a re-run saves over the same rows.
type TradesmanBusiness struct {
	OrganisationID, ProfileID uuid.UUID
	Slug, Name, About         string
	// Owner is the sample account the business belongs to.
	Owner                       uuid.UUID
	OwnerName, OwnerEmail, Role string
}

// Key returns "service-providers/slug", the profile's public address.
func (b TradesmanBusiness) Key() string { return directory.KindServiceProviders + "/" + b.Slug }

// TradesmanBusinesses returns the five sample service businesses.
func TradesmanBusinesses() []TradesmanBusiness {
	mk := func(n int, role, email, person, slug, name, about string) TradesmanBusiness {
		return TradesmanBusiness{OrganisationID: id(fmt.Sprintf("b6%02d", n)), ProfileID: id(fmt.Sprintf("e6%02d", n)),
			Slug: slug, Name: name, About: "Sample business: " + about,
			Owner: id(fmt.Sprintf("d6%02d", n)), OwnerName: person, OwnerEmail: email, Role: role}
	}
	return []TradesmanBusiness{
		mk(1, identity.AccountRoleSalesAgent, TradesmanSalesAgentEmail, "Stella Staging", "sample-home-staging", "Sample Home Staging", "interiors, kitchens and floors made ready before a home is sold."),
		mk(2, identity.AccountRoleLettingsAgent, TradesmanLettingsAgentEmail, "Clara Cleaning", "sample-cleaners", "Sample Cleaners", "cleaning between tenancies, for homes and offices."),
		mk(3, identity.AccountRoleAgencyStaff, TradesmanAgencyStaffEmail, "Sibusiso Security", "sample-security", "Sample Security", "alarms, cameras, gates and guards for homes and business premises."),
		mk(4, identity.AccountRoleLandlord, TradesmanLandlordEmail, "Gift Gardens", "sample-gardens", "Sample Gardens", "gardens, trees and irrigation, laid out and kept."),
		mk(5, identity.AccountRolePrivateSeller, TradesmanSellerEmail, "Blessing Builder", "sample-builders", "Sample Builders", "building, roofing, tiling, carpentry and painting."),
	}
}

func (b TradesmanBusiness) organisation() *Organisation {
	return &Organisation{ID: b.OrganisationID, Name: b.Name, Kind: auth.KindServiceProvider, EnquiryEmail: "enquiries@" + b.Slug + ".example.test"}
}

// tradesmanOrganisations are the sample service businesses' organisations.
func tradesmanOrganisations() []*Organisation {
	var out []*Organisation
	for _, b := range TradesmanBusinesses() {
		out = append(out, b.organisation())
	}
	return out
}

// tradesmanAccounts are the owners of the sample service businesses, each
// holding the one account role it stands for, and the manager of Sample
// Realty (AGENCY_ADMIN).
func tradesmanAccounts() []Account {
	var out []Account
	for _, b := range TradesmanBusinesses() {
		out = append(out, Account{ID: b.Owner, Name: b.OwnerName, Email: b.OwnerEmail, Organisation: b.organisation(),
			MembershipRole: auth.RoleOwner, AccountRoles: []string{b.Role}, Profiles: []string{b.Key()}})
	}
	return append(out, Account{ID: TradesmanAgencyAdminID, Name: "Rumbi Realty", Email: TradesmanAgencyAdminEmail, Organisation: SampleRealty,
		MembershipRole: auth.RoleManager, AccountRoles: []string{identity.AccountRoleAgencyAdmin}})
}

// tradesmanBusinessCity is where the sample service businesses are.
const tradesmanBusinessCity = "harare"

// TradesmanSample is one sample listing of the Tradesmen directory.
type TradesmanSample struct {
	// Profile is "kind/slug" of the listed profile, ProfileID its ID.
	Profile   string
	ProfileID uuid.UUID
	// Email and Role name the sample account that manages the listing and
	// the account role it holds.
	Email, Role string
	// Services are service_trades codes, of the seeded catalogue.
	Services []string
}

// tradesmanRoleSamples are the listings of the accounts that are not
// service providers: account email, the profile the opt-in uses for that
// account, and the services.
var tradesmanRoleSamples = []struct {
	email, profile string
	services       []string
}{
	{BusinessOwnerEmail("sample-developments"), "developers/sample-developments", []string{"builders", "roofing", "paving", "architects", "structural-engineers"}},
	{BusinessOwnerEmail("sample-property-management"), "property-managers/sample-property-management", []string{"handyman", "pest-control", "pool-maintenance", "garden-maintenance", "domestic-cleaning"}},
	{BusinessOwnerEmail(hostFallsStays), "hosts/" + hostFallsStays, []string{"domestic-cleaning", "carpet-cleaning", "garden-maintenance"}},
	{BusinessOwnerEmail("sample-law-chambers"), "solicitors/sample-law-chambers", []string{"legal-and-conveyancing"}},
	// An agency is listed once: its owner and its manager edit the same listing.
	{RealtyAgentEmail, "agencies/sample-realty", []string{"valuations", "land-surveyors", "removals", "office-cleaning"}},
	{TradesmanAgencyAdminEmail, "agencies/sample-realty", nil},
	// An agent with no agency to manage is listed with their own profile.
	{identity.SeedAgentEmail, "agents/tendai-ncube", []string{"valuations", "interior-designers", "curtains-and-blinds"}},
	// People with no public profile: the sample service businesses.
	{TradesmanSalesAgentEmail, "service-providers/sample-home-staging", []string{"interior-designers", "kitchen-fitting", "flooring", "painting"}},
	{TradesmanLettingsAgentEmail, "service-providers/sample-cleaners", []string{"domestic-cleaning", "office-cleaning", "carpet-cleaning", "waste-removal", "pest-control"}},
	{TradesmanAgencyStaffEmail, "service-providers/sample-security", []string{"alarm-systems", "cctv", "security-guards", "gates-and-automation"}},
	{TradesmanLandlordEmail, "service-providers/sample-gardens", []string{"landscaping", "garden-maintenance", "tree-felling", "irrigation"}},
	{TradesmanSellerEmail, "service-providers/sample-builders", []string{"builders", "roofing", "tiling", "carpentry", "painting"}},
}

// tradesmanProviderExtras are the services a sample service provider offers
// besides its trade, which always comes first.
var tradesmanProviderExtras = map[string][]string{
	"sample-plumbers":          {"geysers", "drain-cleaning"},
	"sample-rapid-plumbing":    {"drain-cleaning", "geysers", "handyman"},
	"sample-electricians":      {"generators-and-inverters", "air-conditioning"},
	"sample-sparks":            {"alarm-systems", "cctv", "electric-fencing"},
	"sample-solar-installers":  {"generators-and-inverters", "electrical"},
	"sample-sun-power":         {"generators-and-inverters"},
	"sample-borehole-drillers": {"irrigation", "plumbing"},
	"sample-conveyancers":      {},
	"sample-valuers":           {"quantity-surveyors", "land-surveyors"},
	"sample-movers":            {"waste-removal", "handyman"},
}

// TradesmenOptedOut are eligible sample accounts that are deliberately NOT
// listed, so the opt-in can be tried from nothing:
//
//   - estates.agent2@ has a public agent profile the listing reuses;
//   - estates.owner@ and agency.admin@ manage Sample Estates, whose agency
//     profile the listing reuses (both edit the same listing);
//   - landlord@, seller@, sales.agent@, lettings.agent@, agency.staff@ and
//     agent-b@ have no profile: opting in asks for the business details.
//
// The seed removes a listing left on the two reused profiles by an earlier
// test (tradesmanResetProfiles); a business somebody created is left.
var TradesmenOptedOut = []string{EstatesAgent2Email, EstatesOwnerEmail, AgencyAdminEmail, LandlordEmail, SellerEmail,
	SalesAgentEmail, LettingsAgentEmail, AgencyStaffEmail, identity.SeedAgentBEmail}

// tradesmanResetProfiles are the profiles the opted-out accounts would reuse.
var tradesmanResetProfiles = []string{"agents/chipo-dube", "agencies/sample-estates"}

// TradesmanSamples returns every sample listing: the accounts of the other
// roles first, then the service providers.
func TradesmanSamples() []TradesmanSample {
	profiles := map[string]uuid.UUID{}
	for _, p := range Profiles() {
		profiles[p.Key()] = p.ID
	}
	for _, b := range TradesmanBusinesses() {
		profiles[b.Key()] = b.ProfileID
	}
	roles := map[string]string{}
	for _, a := range Accounts() {
		if len(a.AccountRoles) > 0 {
			roles[a.Email] = a.AccountRoles[0]
		}
	}
	var out []TradesmanSample
	for _, s := range tradesmanRoleSamples {
		// services nil: the account before it manages the same listing.
		services := s.services
		if services == nil {
			services = out[len(out)-1].Services
		}
		out = append(out, TradesmanSample{Profile: s.profile, ProfileID: profiles[s.profile], Email: s.email, Role: roles[s.email], Services: services})
	}
	for _, p := range Sample().Profiles {
		if p.Kind != directory.KindServiceProviders || p.Category == "" {
			continue
		}
		services := []string{Code(p.Category)}
		for _, code := range tradesmanProviderExtras[p.Slug] {
			if !slices.Contains(services, code) {
				services = append(services, code)
			}
		}
		key := p.Kind + "/" + p.Slug
		email := BusinessOwnerEmail(p.Slug)
		out = append(out, TradesmanSample{Profile: key, ProfileID: profiles[key], Email: email, Role: roles[email], Services: services})
	}
	return out
}

// tradesmanBusinessRecord is the public profile of a sample service business.
func tradesmanBusinessRecord(b TradesmanBusiness, now time.Time) directory.Record {
	updated := now.UTC().Truncate(24 * time.Hour)
	// Its trade is the first service it offers, as for every service provider.
	trade := ""
	for _, s := range tradesmanRoleSamples {
		if s.profile == b.Key() && len(s.services) > 0 {
			trade = s.services[0]
		}
	}
	return directory.Record{
		ID: b.ProfileID, Kind: directory.KindServiceProviders, Slug: b.Slug, Name: b.Name, Description: b.About, TradeCode: trade,
		CityCode: tradesmanBusinessCity, MarketCode: MarketCode, Areas: []string{}, Services: []string{},
		Verified: true, VerifiedAt: &updated, Status: directory.StatusActive, UpdatedAt: updated, OrganisationID: b.OrganisationID,
	}
}

// seedMemoryTradesmen puts the sample service businesses' profiles and every
// sample listing into the in-memory directory.
func seedMemoryTradesmen(ds *directory.MemoryStore, now time.Time) {
	for _, b := range TradesmanBusinesses() {
		ds.Put(tradesmanBusinessRecord(b, now))
	}
	for _, s := range TradesmanSamples() {
		_ = ds.SaveTradesmanListing(context.Background(), s.ProfileID, true, s.Services, uuid.Nil, now)
	}
}

// seedMemoryTradesmanProfiles lets the sample service businesses receive
// enquiries.
func seedMemoryTradesmanProfiles(store *businessenquiries.MemoryStore) {
	for _, b := range TradesmanBusinesses() {
		store.PutProfile(businessenquiries.Profile{
			ID: b.ProfileID, Kind: directory.KindServiceProviders, Slug: b.Slug, Name: b.Name,
			MarketID: MarketID(MarketCode), Status: businessenquiries.ProfileActive,
			OrganisationID: b.OrganisationID, OrganisationEligible: true,
		})
	}
}

// seedPostgresTradesmen writes the sample service businesses' profiles and
// every sample listing (needs migration 0069), after the organisations, the
// accounts and the profiles. Re-runnable: the profiles are saved over by
// their fixed IDs, and each listed profile is put back to its sample
// selection.
func seedPostgresTradesmen(ctx context.Context, tx pgx.Tx, now time.Time) error {
	market := MarketID(MarketCode)
	for _, b := range TradesmanBusinesses() {
		r := tradesmanBusinessRecord(b, now)
		if _, err := tx.Exec(ctx, `
			INSERT INTO directory_profiles (id, market_id, kind, slug, name, organisation_id, status, about, city_code,
			                                verified, verified_at, sponsored, areas, services, created_at, updated_at, trade_code)
			VALUES ($1, $2, $3, $4, $5, $6, 'ACTIVE', $7, $8, true, $9, false, '{}', '{}', $9, $9, $10)
			ON CONFLICT (id) DO UPDATE
			SET market_id = EXCLUDED.market_id, kind = EXCLUDED.kind, slug = EXCLUDED.slug, name = EXCLUDED.name,
			    organisation_id = EXCLUDED.organisation_id, status = 'ACTIVE', about = EXCLUDED.about,
			    city_code = EXCLUDED.city_code, trade_code = EXCLUDED.trade_code, verified = true,
			    verified_at = COALESCE(directory_profiles.verified_at, EXCLUDED.verified_at), updated_at = EXCLUDED.updated_at`,
			r.ID, market, r.Kind, r.Slug, r.Name, r.OrganisationID, r.Description, r.CityCode, r.UpdatedAt, r.TradeCode); err != nil {
			return fmt.Errorf("seed tradesman profile %s: %w", b.Slug, err)
		}
	}
	done := map[uuid.UUID]bool{}
	for _, s := range TradesmanSamples() {
		if done[s.ProfileID] {
			continue
		}
		done[s.ProfileID] = true
		if _, err := tx.Exec(ctx, `
			INSERT INTO tradesman_listings (profile_id, status, created_at, updated_at) VALUES ($1, 'LISTED', $2, $2)
			ON CONFLICT (profile_id) DO UPDATE SET status = 'LISTED', changed_by = NULL, updated_at = EXCLUDED.updated_at`,
			s.ProfileID, now); err != nil {
			return fmt.Errorf("seed tradesman listing %s: %w", s.Profile, err)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM tradesman_listing_services WHERE profile_id = $1`, s.ProfileID); err != nil {
			return fmt.Errorf("seed tradesman listing %s: %w", s.Profile, err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO tradesman_listing_services (profile_id, service_code) SELECT $1, unnest($2::text[])`,
			s.ProfileID, s.Services); err != nil {
			return fmt.Errorf("seed tradesman services of %s: %w", s.Profile, err)
		}
	}
	// The opted-out accounts start from nothing again.
	for _, p := range Profiles() {
		if slices.Contains(tradesmanResetProfiles, p.Key()) {
			if _, err := tx.Exec(ctx, `DELETE FROM tradesman_listings WHERE profile_id = $1`, p.ID); err != nil {
				return fmt.Errorf("reset the tradesman listing of %s: %w", p.Key(), err)
			}
		}
	}
	return nil
}
