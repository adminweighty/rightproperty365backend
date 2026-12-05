package app

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"rightproperty365.com/backend/internal/modules/businessenquiries"
	"rightproperty365.com/backend/internal/modules/directory"
	"rightproperty365.com/backend/internal/modules/identity"
	"rightproperty365.com/backend/internal/modules/reference"
	"rightproperty365.com/backend/internal/platform/auth"
)

// ServiceCatalogue reads the categories and services of the Tradesmen
// directory from the reference data on every call, inactive rows included,
// so an administrator's change applies at once. A service is active only
// when its own row and its category's row are.
func ServiceCatalogue(store reference.Store) directory.CatalogueSource {
	return func(ctx context.Context) (directory.Catalogue, error) {
		categories, err := store.List(ctx, reference.SetServiceCategories, reference.Filter{IncludeInactive: true})
		if err != nil {
			return directory.Catalogue{}, err
		}
		services, err := store.List(ctx, reference.SetServiceTrades, reference.Filter{IncludeInactive: true})
		if err != nil {
			return directory.Catalogue{}, err
		}
		out := directory.Catalogue{}
		active := map[string]bool{}
		for _, c := range categories {
			row := directory.CatalogueCategory{Code: c.Code, Label: c.Label, Active: c.Active}
			if c.Description != nil {
				row.Description = *c.Description
			}
			active[c.Code] = c.Active
			out.Categories = append(out.Categories, row)
		}
		for _, it := range services {
			row := directory.CatalogueService{Code: it.Code, Label: it.Label}
			if it.ParentCode != nil {
				row.Category = *it.ParentCode
			}
			row.Active = it.Active && active[row.Category]
			out.Services = append(out.Services, row)
		}
		return out, nil
	}
}

// MemoryTradesmanBusiness is the directory.BusinessCreator of the in-memory
// process: the organisation, the owner's membership, the public profile and
// the enquiry recipient, as the Postgres store writes them in one transaction.
func MemoryTradesmanBusiness(accounts *identity.MemoryStore, profiles *directory.MemoryStore, enquiries *businessenquiries.MemoryStore,
	marketID func(code string) (uuid.UUID, bool)) directory.BusinessCreator {
	return func(_ context.Context, b directory.NewBusiness) (directory.Record, error) {
		market, ok := marketID(b.MarketCode)
		if !ok {
			return directory.Record{}, fmt.Errorf("create business: unknown market %q", b.MarketCode)
		}
		accounts.PutOrganisation(identity.MemoryOrganisation{ID: b.OrganisationID, Name: b.Name, Kind: directory.OrganisationKindServiceProvider, MarketCode: b.MarketCode})
		if err := accounts.SetMembershipWithTitle(b.UserID, b.OrganisationID, b.MarketCode, auth.RoleOwner, "", b.At); err != nil {
			return directory.Record{}, err
		}
		slug := b.Slug
		for n := 2; profiles.Has(directory.KindServiceProviders, slug); n++ {
			slug = fmt.Sprintf("%s-%d", b.Slug, n)
		}
		r := directory.Record{
			ID: b.ProfileID, Kind: directory.KindServiceProviders, Slug: slug, Name: b.Name, Description: b.Description,
			CityCode: b.CityCode, CityName: b.CityName, RegionName: b.RegionName, MarketCode: b.MarketCode,
			Areas: []string{}, Services: []string{}, Verified: true, VerifiedAt: &b.At, Status: directory.StatusActive, UpdatedAt: b.At,
			OrganisationID: b.OrganisationID,
		}
		profiles.Put(r)
		enquiries.PutProfile(businessenquiries.Profile{
			ID: b.ProfileID, Kind: r.Kind, Slug: slug, Name: b.Name, MarketID: market,
			Status: businessenquiries.ProfileActive, OrganisationID: b.OrganisationID, OrganisationEligible: true,
		})
		return r, nil
	}
}
