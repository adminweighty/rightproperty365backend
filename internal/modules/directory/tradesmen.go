package directory

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"rightproperty365.com/backend/internal/modules/listings"
	"rightproperty365.com/backend/internal/platform/auth"
	"rightproperty365.com/backend/internal/platform/httpx"
)

// The Tradesmen directory (API 0.68.0).
//
// A tradesman is not a new kind of profile: it is a directory profile that
// opted in ("List My Services in the Tradesmen Directory") and chose the
// services it offers. An agency, a host or a solicitor that also offers a
// service is listed with the profile it already has, so a business never has
// two public profiles. Someone with no profile (a landlord, a private
// seller) gives the minimum business details and gets a service-provider
// profile.
//
// The services are the service_trades reference rows, each under a
// service_categories row (its parent_code). Only an administrator creates
// either. A deactivated service, or a service of a deactivated category, is
// hidden everywhere and refused in new input; the selections that name it
// are kept.

// KindServiceProviders is the directory kind of the service providers.
const KindServiceProviders = "service-providers"

// OrganisationKindServiceProvider is the kind of the organisation created
// for somebody who opts in without a business profile.
const OrganisationKindServiceProvider = "SERVICE_PROVIDER"

// Limits of the opt-in.
const (
	MaxTradesmanServices    = 20
	MaxBusinessName         = 120
	MaxBusinessDescription  = 2000
	maxBusinessPlaceName    = 120
	accountRoleStatusActive = "ACTIVE"
)

// The seeker roles: customers, who cannot list services.
var seekerRoles = []string{"CONSUMER", "TENANT"}

// Reasons an account cannot opt in.
const (
	ReasonSeekerOnly      = "SEEKER_ONLY"
	ReasonRoleNotVerified = "ROLE_NOT_VERIFIED"
)

// CodeTradesmenNotEligible: the account may not list services.
const CodeTradesmenNotEligible = "TRADESMEN_NOT_ELIGIBLE"

// ErrTradesmenNotEligible: a seeker-only account, or one whose professional
// role is not verified yet.
var ErrTradesmenNotEligible = errors.New("the account cannot be listed in the tradesmen directory")

// CatalogueCategory is one category of services.
type CatalogueCategory struct {
	Code, Label, Description string
	Active                   bool
}

// CatalogueService is one service and the category it belongs to.
type CatalogueService struct {
	Code, Label, Category string
	// Active is false when the service or its category is deactivated.
	Active bool
}

// Catalogue is every category and service, inactive ones included, in the
// order they are shown.
type Catalogue struct {
	Categories []CatalogueCategory
	Services   []CatalogueService
}

func (c Catalogue) category(code string) (CatalogueCategory, bool) {
	for _, it := range c.Categories {
		if it.Code == code {
			return it, true
		}
	}
	return CatalogueCategory{}, false
}

func (c Catalogue) service(code string) (CatalogueService, bool) {
	for _, it := range c.Services {
		if it.Code == code {
			return it, true
		}
	}
	return CatalogueService{}, false
}

// activeCodes returns the codes of the active services, optionally of one category.
func (c Catalogue) activeCodes(category string) []string {
	out := []string{}
	for _, it := range c.Services {
		if it.Active && (category == "" || it.Category == category) {
			out = append(out, it.Code)
		}
	}
	return out
}

// CatalogueSource reads the service catalogue from the reference data.
type CatalogueSource func(ctx context.Context) (Catalogue, error)

// NewBusiness is the minimum business profile of somebody who opts in
// without one.
type NewBusiness struct {
	ProfileID, OrganisationID, UserID uuid.UUID
	Name, Description, Slug           string
	MarketCode                        string
	CityCode, CityName, RegionName    string
	At                                time.Time
}

// BusinessCreator creates the organisation (kind SERVICE_PROVIDER, the user
// its owner) and its public service-providers profile in one step, and
// returns the profile. The slug is made unique.
type BusinessCreator func(ctx context.Context, b NewBusiness) (Record, error)

// TradesmanStore holds who is listed and the services they chose.
type TradesmanStore interface {
	// TradesmanList returns one page of PUBLIC profiles that are listed and
	// offer at least one of services, sponsored first, then by name, with
	// the total. f.Q matches the profile's text or any service of f.QServices.
	TradesmanList(ctx context.Context, f Filter, services []string, limit, offset int) ([]Record, int, error)
	// TradesmanSelections returns the chosen services of the PUBLIC listed
	// profiles with those IDs (every one when ids is nil).
	TradesmanSelections(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID][]string, error)
	// TradesmanListing returns whether a profile (in any status) is listed
	// and what it chose; exists is false when it never opted in.
	TradesmanListing(ctx context.Context, profileID uuid.UUID) (listed bool, services []string, exists bool, err error)
	// SaveTradesmanListing opts a profile in or out. services nil keeps the
	// stored selection (opting out); otherwise it replaces it.
	SaveTradesmanListing(ctx context.Context, profileID uuid.UUID, listed bool, services []string, by uuid.UUID, now time.Time) error
}

// SetTradesmen gives the Service the Tradesmen directory: where listings
// are kept, the service catalogue and how a business is created.
func (s *Service) SetTradesmen(store TradesmanStore, catalogue CatalogueSource, create BusinessCreator) {
	s.tradesmen, s.catalogue, s.createBusiness = store, catalogue, create
}

// OfferedService is a service as it is shown.
type OfferedService struct {
	Code     string         `json:"code"`
	Label    string         `json:"label"`
	Category listings.Coded `json:"category"`
}

// TradesmanProfile is a profile of the Tradesmen directory.
type TradesmanProfile struct {
	Profile
	OfferedServices []OfferedService `json:"offered_services"`
}

// TradesmanInfo is what a profile's detail says about its listing.
type TradesmanInfo struct {
	Services []OfferedService `json:"services"`
}

// TradesmanPage is one page of the Tradesmen directory.
type TradesmanPage struct {
	Items      []TradesmanProfile `json:"items"`
	Page       int                `json:"page"`
	PageSize   int                `json:"page_size"`
	Total      int                `json:"total"`
	TotalPages int                `json:"total_pages"`
}

// TradesmanFilter narrows the Tradesmen directory.
type TradesmanFilter struct {
	Filter
	Category string
	Service  string
}

func (s *Service) loadCatalogue(ctx context.Context) (Catalogue, error) {
	if s.catalogue == nil || s.tradesmen == nil {
		return Catalogue{}, errors.New("directory: the tradesmen directory is not configured")
	}
	c, err := s.catalogue(ctx)
	if err != nil {
		return Catalogue{}, fmt.Errorf("load the service catalogue: %w", err)
	}
	return c, nil
}

// offered turns chosen codes into what is shown: active services only, in
// catalogue order.
func offered(c Catalogue, chosen []string) []OfferedService {
	out := []OfferedService{}
	for _, it := range c.Services {
		if !it.Active || !slices.Contains(chosen, it.Code) {
			continue
		}
		category, _ := c.category(it.Category)
		out = append(out, OfferedService{Code: it.Code, Label: it.Label, Category: listings.Coded{Code: category.Code, Label: category.Label}})
	}
	return out
}

// Tradesmen returns one page of the Tradesmen directory.
func (s *Service) Tradesmen(ctx context.Context, f TradesmanFilter, page, size int) (TradesmanPage, error) {
	catalogue, err := s.loadCatalogue(ctx)
	if err != nil {
		return TradesmanPage{}, err
	}
	fields := map[string]string{}
	if c, ok := catalogue.category(f.Category); f.Category != "" && (!ok || !c.Active) {
		fields["category"] = "is not a known value; see GET /v1/reference/service_categories"
	}
	services := catalogue.activeCodes(f.Category)
	if f.Service != "" {
		switch it, ok := catalogue.service(f.Service); {
		case !ok || !it.Active:
			fields["service"] = "is not a known value; see GET /v1/reference/service_trades"
		case f.Category != "" && it.Category != f.Category:
			fields["service"] = "is not a service of that category"
		default:
			services = []string{f.Service}
		}
	}
	cities, err := s.ref.Labels(ctx, SetCities)
	if err != nil {
		return TradesmanPage{}, err
	}
	trades, err := s.ref.Labels(ctx, SetServiceTrades)
	if err != nil {
		return TradesmanPage{}, err
	}
	places, err := s.placeNames(ctx)
	if err != nil {
		return TradesmanPage{}, err
	}
	s.checkPlaces(&f.Filter, cities, places, fields)
	if len(fields) > 0 {
		return TradesmanPage{}, &ValidationError{Fields: fields}
	}
	// A keyword also finds a tradesman by a service or category name.
	if q := strings.ToLower(f.Q); q != "" {
		f.QServices = []string{}
		for _, it := range catalogue.Services {
			category, _ := catalogue.category(it.Category)
			if it.Active && slices.Contains(services, it.Code) &&
				(strings.Contains(strings.ToLower(it.Label), q) || strings.Contains(strings.ToLower(category.Label), q)) {
				f.QServices = append(f.QServices, it.Code)
			}
		}
	}
	records, total, err := s.tradesmen.TradesmanList(ctx, f.Filter, services, size, (page-1)*size)
	if err != nil {
		return TradesmanPage{}, fmt.Errorf("list tradesmen: %w", err)
	}
	ids := make([]uuid.UUID, 0, len(records))
	for _, r := range records {
		ids = append(ids, r.ID)
	}
	chosen := map[uuid.UUID][]string{}
	if len(ids) > 0 {
		if chosen, err = s.tradesmen.TradesmanSelections(ctx, ids); err != nil {
			return TradesmanPage{}, err
		}
	}
	out := TradesmanPage{Items: make([]TradesmanProfile, 0, len(records)), Page: page, PageSize: size, Total: total, TotalPages: (total + size - 1) / size}
	for _, r := range records {
		p, _, err := s.present(ctx, r, cities, trades)
		if err != nil {
			return TradesmanPage{}, err
		}
		places.locate(&p, r)
		out.Items = append(out.Items, TradesmanProfile{Profile: p, OfferedServices: offered(catalogue, chosen[r.ID])})
	}
	ptrs := make([]*Profile, len(out.Items))
	for i := range out.Items {
		ptrs[i] = &out.Items[i].Profile
	}
	if err := s.rate(ctx, records, ptrs); err != nil {
		return TradesmanPage{}, err
	}
	return out, nil
}

// CategoryCount is a category of the Tradesmen directory with its services
// and how many public tradesmen offer each.
type CategoryCount struct {
	Code        string         `json:"code"`
	Label       string         `json:"label"`
	Description string         `json:"description"`
	Count       int            `json:"count"`
	Services    []ServiceCount `json:"services"`
}

// ServiceCount is a service and how many public tradesmen offer it.
type ServiceCount struct {
	Code  string `json:"code"`
	Label string `json:"label"`
	Count int    `json:"count"`
}

// TradesmanServices returns the active categories that have at least one
// active service, with counts.
func (s *Service) TradesmanServices(ctx context.Context) ([]CategoryCount, error) {
	catalogue, err := s.loadCatalogue(ctx)
	if err != nil {
		return nil, err
	}
	chosen, err := s.tradesmen.TradesmanSelections(ctx, nil)
	if err != nil {
		return nil, err
	}
	out := []CategoryCount{}
	for _, c := range catalogue.Categories {
		if !c.Active {
			continue
		}
		row := CategoryCount{Code: c.Code, Label: c.Label, Description: c.Description, Services: []ServiceCount{}}
		for _, it := range catalogue.Services {
			if it.Active && it.Category == c.Code {
				row.Services = append(row.Services, ServiceCount{Code: it.Code, Label: it.Label})
			}
		}
		if len(row.Services) == 0 {
			continue
		}
		for _, codes := range chosen {
			inCategory := false
			for i, it := range row.Services {
				if slices.Contains(codes, it.Code) {
					row.Services[i].Count++
					inCategory = true
				}
			}
			if inCategory {
				row.Count++
			}
		}
		out = append(out, row)
	}
	return out, nil
}

// tradesmanInfo is the `tradesman` of a profile's detail: nil unless it is listed.
func (s *Service) tradesmanInfo(ctx context.Context, r Record) (*TradesmanInfo, error) {
	if s.tradesmen == nil || s.catalogue == nil {
		return nil, nil
	}
	chosen, err := s.tradesmen.TradesmanSelections(ctx, []uuid.UUID{r.ID})
	if err != nil {
		return nil, err
	}
	codes, ok := chosen[r.ID]
	if !ok {
		return nil, nil
	}
	catalogue, err := s.loadCatalogue(ctx)
	if err != nil {
		return nil, err
	}
	services := offered(catalogue, codes)
	if len(services) == 0 {
		return nil, nil
	}
	return &TradesmanInfo{Services: services}, nil
}

// ---------------------------------------------------------------------------
// Opting in
// ---------------------------------------------------------------------------

// MyService is one service of the caller's selection. Active is false for
// a service that has been deactivated since: it is kept, and not shown.
type MyService struct {
	OfferedService
	Active bool `json:"active"`
}

// MyProfileRef is the profile the caller's listing uses.
type MyProfileRef struct {
	Kind   string `json:"kind"`
	Slug   string `json:"slug"`
	Name   string `json:"name"`
	Public bool   `json:"public"`
}

// TradesmanLimits are the limits of the opt-in form.
type TradesmanLimits struct {
	Services    int `json:"services"`
	Name        int `json:"name"`
	Description int `json:"description"`
}

// MyTradesmanListing is the caller's own listing.
type MyTradesmanListing struct {
	Eligible      bool            `json:"eligible"`
	Reason        *string         `json:"reason"`
	Listed        bool            `json:"listed"`
	NeedsBusiness bool            `json:"needs_business"`
	Profile       *MyProfileRef   `json:"profile"`
	Services      []MyService     `json:"services"`
	Limits        TradesmanLimits `json:"limits"`
}

// eligibility says whether the account may list services: it needs a role
// other than the seeker roles, and that role must be active (verified).
func eligibility(p *auth.Principal) (ok bool, reason string) {
	professional := false
	for _, r := range p.AccountRoles {
		if slices.Contains(seekerRoles, r.Role) {
			continue
		}
		professional = true
		if r.Status == accountRoleStatusActive {
			return true, ""
		}
	}
	if professional {
		return false, ReasonRoleNotVerified
	}
	return false, ReasonSeekerOnly
}

// tradesmanProfile picks the profile the caller's listing uses: a business
// profile they own or manage (a service provider's first), else their own
// agent profile. ok is false when they have none.
func (s *Service) tradesmanProfile(ctx context.Context, p *auth.Principal) (Record, bool, error) {
	records, err := s.store.Managed(ctx, p.OrganisationIDs(auth.RoleOwner, auth.RoleManager), p.UserID)
	if err != nil {
		return Record{}, false, err
	}
	rank := func(r Record) int {
		switch r.Kind {
		case KindServiceProviders:
			return 0
		case KindAgents:
			return 2
		}
		return 1
	}
	var mine []Record
	for _, r := range records {
		if p.MayManageProfile(r.OrganisationID, r.AgentUserID) {
			mine = append(mine, r)
		}
	}
	if len(mine) == 0 {
		return Record{}, false, nil
	}
	sort.SliceStable(mine, func(i, j int) bool {
		if rank(mine[i]) != rank(mine[j]) {
			return rank(mine[i]) < rank(mine[j])
		}
		if mine[i].Name != mine[j].Name {
			return mine[i].Name < mine[j].Name
		}
		return mine[i].ID.String() < mine[j].ID.String()
	})
	return mine[0], true, nil
}

func (s *Service) myListing(ctx context.Context, p *auth.Principal, catalogue Catalogue) (MyTradesmanListing, error) {
	out := MyTradesmanListing{Services: []MyService{}, Limits: TradesmanLimits{Services: MaxTradesmanServices, Name: MaxBusinessName, Description: MaxBusinessDescription}}
	ok, reason := eligibility(p)
	out.Eligible = ok
	if !ok {
		out.Reason = &reason
	}
	r, has, err := s.tradesmanProfile(ctx, p)
	if err != nil {
		return MyTradesmanListing{}, err
	}
	if !has {
		out.NeedsBusiness = ok
		return out, nil
	}
	out.Profile = &MyProfileRef{Kind: r.Kind, Slug: r.Slug, Name: r.Name, Public: r.Status == StatusActive && r.Verified}
	listed, codes, _, err := s.tradesmen.TradesmanListing(ctx, r.ID)
	if err != nil {
		return MyTradesmanListing{}, err
	}
	out.Listed = listed && ok
	for _, it := range catalogue.Services {
		if slices.Contains(codes, it.Code) {
			category, _ := catalogue.category(it.Category)
			out.Services = append(out.Services, MyService{Active: it.Active,
				OfferedService: OfferedService{Code: it.Code, Label: it.Label, Category: listings.Coded{Code: category.Code, Label: category.Label}}})
		}
	}
	return out, nil
}

// MyTradesmanListing returns the caller's own listing.
func (s *Service) MyTradesmanListing(ctx context.Context, p *auth.Principal) (MyTradesmanListing, error) {
	catalogue, err := s.loadCatalogue(ctx)
	if err != nil {
		return MyTradesmanListing{}, err
	}
	return s.myListing(ctx, p, catalogue)
}

// BusinessInput is the minimum business profile in the opt-in body.
type BusinessInput struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Country     string `json:"country"`
	City        string `json:"city"`
	CityName    string `json:"city_name"`
	RegionName  string `json:"region_name"`
}

// TradesmanInput is the body of PUT /v1/me/tradesman-listing.
type TradesmanInput struct {
	Services []string       `json:"services"`
	Business *BusinessInput `json:"business"`
}

func (s *Service) checkBusiness(ctx context.Context, in *BusinessInput, fields map[string]string) (NewBusiness, error) {
	if in == nil {
		fields["business"] = "is required: you have no business profile yet"
		return NewBusiness{}, nil
	}
	b := NewBusiness{Name: strings.TrimSpace(in.Name), Description: strings.TrimSpace(in.Description),
		MarketCode: strings.ToUpper(strings.TrimSpace(in.Country)), CityCode: strings.TrimSpace(in.City),
		CityName: strings.TrimSpace(in.CityName), RegionName: strings.TrimSpace(in.RegionName)}
	switch n := utf8.RuneCountInString(b.Name); {
	case n == 0:
		fields["business.name"] = "is required"
	case n > MaxBusinessName:
		fields["business.name"] = fmt.Sprintf("must be at most %d characters", MaxBusinessName)
	}
	switch n := utf8.RuneCountInString(b.Description); {
	case n == 0:
		fields["business.description"] = "is required"
	case n > MaxBusinessDescription:
		fields["business.description"] = fmt.Sprintf("must be at most %d characters", MaxBusinessDescription)
	}
	places, err := s.placeNames(ctx)
	if err != nil {
		return NewBusiness{}, err
	}
	if _, ok := places.geo.Countries[b.MarketCode]; !ok {
		fields["business.country"] = "is not a known country; see GET /v1/countries"
		return b, nil
	}
	switch {
	case b.CityCode != "":
		cities, err := s.ref.Labels(ctx, SetCities)
		if err != nil {
			return NewBusiness{}, err
		}
		if _, ok := cities[b.CityCode]; !ok || places.countryOf(b.CityCode) != b.MarketCode {
			fields["business.city"] = "is not a city of that country; see GET /v1/reference/cities"
		}
		b.CityName, b.RegionName = "", ""
	case b.CityName == "":
		fields["business.city"] = "is required (or city_name where the country has no list of cities)"
	case utf8.RuneCountInString(b.CityName) > maxBusinessPlaceName || utf8.RuneCountInString(b.RegionName) > maxBusinessPlaceName:
		fields["business.city_name"] = fmt.Sprintf("must be at most %d characters", maxBusinessPlaceName)
	}
	return b, nil
}

// slugOf makes a URL slug from a business name.
func slugOf(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
		default:
			dash = true
		}
		if b.Len() >= 60 {
			break
		}
	}
	if b.Len() == 0 {
		return "business"
	}
	return b.String()
}

// ListAsTradesman opts the caller in, or replaces their selection.
func (s *Service) ListAsTradesman(ctx context.Context, p *auth.Principal, in TradesmanInput) (MyTradesmanListing, error) {
	if ok, _ := eligibility(p); !ok {
		return MyTradesmanListing{}, ErrTradesmenNotEligible
	}
	catalogue, err := s.loadCatalogue(ctx)
	if err != nil {
		return MyTradesmanListing{}, err
	}
	fields := map[string]string{}
	services := []string{}
	for _, code := range in.Services {
		code = strings.TrimSpace(code)
		if it, ok := catalogue.service(code); !ok || !it.Active {
			fields["services"] = "contains a value that is not an active service; see GET /v1/reference/service_trades"
			break
		}
		if !slices.Contains(services, code) {
			services = append(services, code)
		}
	}
	if _, bad := fields["services"]; !bad {
		switch {
		case len(services) == 0:
			fields["services"] = "choose at least one service"
		case len(services) > MaxTradesmanServices:
			fields["services"] = fmt.Sprintf("choose at most %d services", MaxTradesmanServices)
		}
	}
	r, has, err := s.tradesmanProfile(ctx, p)
	if err != nil {
		return MyTradesmanListing{}, err
	}
	var business NewBusiness
	if !has {
		if business, err = s.checkBusiness(ctx, in.Business, fields); err != nil {
			return MyTradesmanListing{}, err
		}
	}
	if len(fields) > 0 {
		return MyTradesmanListing{}, &ValidationError{Fields: fields}
	}
	now := s.clock().UTC()
	if !has {
		if s.createBusiness == nil {
			return MyTradesmanListing{}, errors.New("directory: no business creator")
		}
		business.ProfileID, business.OrganisationID, business.UserID, business.Slug, business.At = uuid.New(), uuid.New(), p.UserID, slugOf(business.Name), now
		if r, err = s.createBusiness(ctx, business); err != nil {
			return MyTradesmanListing{}, fmt.Errorf("create the business profile: %w", err)
		}
	}
	if err := s.tradesmen.SaveTradesmanListing(ctx, r.ID, true, services, p.UserID, now); err != nil {
		return MyTradesmanListing{}, fmt.Errorf("save the tradesman listing: %w", err)
	}
	s.audit(ctx, "tradesman.listed", p, r)
	out := MyTradesmanListing{Eligible: true, Listed: true, Services: []MyService{},
		Profile: &MyProfileRef{Kind: r.Kind, Slug: r.Slug, Name: r.Name, Public: r.Status == StatusActive && r.Verified},
		Limits:  TradesmanLimits{Services: MaxTradesmanServices, Name: MaxBusinessName, Description: MaxBusinessDescription}}
	for _, it := range offered(catalogue, services) {
		out.Services = append(out.Services, MyService{OfferedService: it, Active: true})
	}
	return out, nil
}

// LeaveTradesmen opts the caller out. The selection is kept. Opting out is
// always allowed, also for an account that is no longer eligible.
func (s *Service) LeaveTradesmen(ctx context.Context, p *auth.Principal) error {
	if s.tradesmen == nil {
		return errors.New("directory: the tradesmen directory is not configured")
	}
	r, has, err := s.tradesmanProfile(ctx, p)
	if err != nil || !has {
		return err
	}
	if _, _, exists, err := s.tradesmen.TradesmanListing(ctx, r.ID); err != nil || !exists {
		return err
	}
	if err := s.tradesmen.SaveTradesmanListing(ctx, r.ID, false, nil, p.UserID, s.clock().UTC()); err != nil {
		return err
	}
	s.audit(ctx, "tradesman.withdrawn", p, r)
	return nil
}

// ---------------------------------------------------------------------------
// HTTP
// ---------------------------------------------------------------------------

// Tradesmen handles GET /v1/tradesmen.
func (h *Handler) Tradesmen(w http.ResponseWriter, r *http.Request) {
	v := r.URL.Query()
	fields := map[string]string{}
	page, size := listings.ParsePaging(v, fields)
	f := TradesmanFilter{Category: strings.TrimSpace(v.Get("category")), Service: strings.TrimSpace(v.Get("service"))}
	f.Q, f.City = strings.TrimSpace(v.Get("q")), v.Get("city")
	f.Country, f.Region = strings.ToUpper(strings.TrimSpace(v.Get("country"))), strings.TrimSpace(v.Get("region"))
	if len([]rune(f.Q)) > 100 {
		fields["q"] = "must be at most 100 characters"
	}
	if len(fields) > 0 {
		h.fail(w, r, &ValidationError{Fields: fields})
		return
	}
	out, err := h.svc.Tradesmen(r.Context(), f, page, size)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	httpx.WriteCacheableJSON(w, r, out, listings.CacheMaxAge, listings.CacheStale)
}

type tradesmanServicesResponse struct {
	Categories []CategoryCount `json:"categories"`
}

// TradesmanServices handles GET /v1/tradesmen/services.
func (h *Handler) TradesmanServices(w http.ResponseWriter, r *http.Request) {
	out, err := h.svc.TradesmanServices(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	httpx.WriteCacheableJSON(w, r, tradesmanServicesResponse{Categories: out}, listings.CacheMaxAge, listings.CacheStale)
}

// MyTradesmanListing handles GET /v1/me/tradesman-listing.
func (h *Handler) MyTradesmanListing(w http.ResponseWriter, r *http.Request) {
	p := principal(w, r)
	if p == nil {
		return
	}
	out, err := h.svc.MyTradesmanListing(r.Context(), p)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	private(w)
	httpx.WriteJSON(w, http.StatusOK, out)
}

// PutTradesmanListing handles PUT /v1/me/tradesman-listing.
func (h *Handler) PutTradesmanListing(w http.ResponseWriter, r *http.Request) {
	p := principal(w, r)
	if p == nil {
		return
	}
	var in TradesmanInput
	if !httpx.DecodeJSON(w, r, &in) {
		return
	}
	out, err := h.svc.ListAsTradesman(r.Context(), p, in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	private(w)
	httpx.WriteJSON(w, http.StatusOK, out)
}

// DeleteTradesmanListing handles DELETE /v1/me/tradesman-listing.
func (h *Handler) DeleteTradesmanListing(w http.ResponseWriter, r *http.Request) {
	p := principal(w, r)
	if p == nil {
		return
	}
	if err := h.svc.LeaveTradesmen(r.Context(), p); err != nil {
		h.fail(w, r, err)
		return
	}
	private(w)
	w.WriteHeader(http.StatusNoContent)
}
