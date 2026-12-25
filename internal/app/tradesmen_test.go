package app

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"rightproperty365.com/backend/internal/devseed"
	"rightproperty365.com/backend/internal/modules/identity"
)

type offeredBody struct {
	Code     string `json:"code"`
	Label    string `json:"label"`
	Category struct {
		Code  string `json:"code"`
		Label string `json:"label"`
	} `json:"category"`
	Active *bool `json:"active"`
}

type myTradesmanBody struct {
	Eligible      bool    `json:"eligible"`
	Reason        *string `json:"reason"`
	Listed        bool    `json:"listed"`
	NeedsBusiness bool    `json:"needs_business"`
	Profile       *struct {
		Kind   string `json:"kind"`
		Slug   string `json:"slug"`
		Name   string `json:"name"`
		Public bool   `json:"public"`
	} `json:"profile"`
	Services []offeredBody `json:"services"`
	Limits   struct {
		Services int `json:"services"`
	} `json:"limits"`
}

type tradesmanPageBody struct {
	Items []struct {
		Kind            string        `json:"kind"`
		Slug            string        `json:"slug"`
		Name            string        `json:"name"`
		OfferedServices []offeredBody `json:"offered_services"`
	} `json:"items"`
	Total int `json:"total"`
}

// offered returns the services shown for one profile of the page.
func (p tradesmanPageBody) offered(kind, slug string) string {
	for _, it := range p.Items {
		if it.Kind == kind && it.Slug == slug {
			return codesOf(it.OfferedServices)
		}
	}
	return ""
}

func (p tradesmanPageBody) has(kind, slug string) bool {
	for _, it := range p.Items {
		if it.Kind == kind && it.Slug == slug {
			return true
		}
	}
	return false
}

func (e *env) tradesmen(query string) tradesmanPageBody {
	e.t.Helper()
	rec := e.get("/v1/tradesmen?page_size=48" + query)
	wantStatus(e.t, rec, http.StatusOK)
	return decode[tradesmanPageBody](e.t, rec)
}

func (e *env) myTradesman(as reqOpt) myTradesmanBody {
	e.t.Helper()
	rec := e.get("/v1/me/tradesman-listing", as)
	wantStatus(e.t, rec, http.StatusOK)
	return decode[myTradesmanBody](e.t, rec)
}

func codesOf(services []offeredBody) string {
	var out []string
	for _, s := range services {
		out = append(out, s.Code)
	}
	slices.Sort(out)
	return strings.Join(out, ",")
}

var landlordBusiness = obj{"name": "Lloyd's Handyman Services", "description": "Repairs and upkeep for rented homes.", "country": "ZW", "city": "harare"}

// Customers (the seeker roles) cannot be listed, and neither can a
// professional whose role is still waiting for verification. The API says
// so: hiding the menu item is not the control.
func TestTradesmenEligibility(t *testing.T) {
	e := newEnv(t)
	for _, role := range []string{identity.AccountRoleConsumer, identity.AccountRoleTenant} {
		seeker := browser(e.selfRegister(strings.ToLower(role)+"-seeker@example.com", role))
		mine := e.myTradesman(seeker)
		if mine.Eligible || mine.Reason == nil || *mine.Reason != "SEEKER_ONLY" || mine.NeedsBusiness || mine.Listed {
			t.Fatalf("%s: %+v", role, mine)
		}
		wantError(t, e.put("/v1/me/tradesman-listing", obj{"services": []string{"plumbing"}, "business": landlordBusiness}, seeker),
			http.StatusForbidden, "TRADESMEN_NOT_ELIGIBLE")
	}
	// A landlord who has not been verified yet.
	pending := browser(e.selfRegister("new-landlord@example.com", identity.AccountRoleLandlord))
	if mine := e.myTradesman(pending); mine.Eligible || mine.Reason == nil || *mine.Reason != "ROLE_NOT_VERIFIED" {
		t.Fatalf("pending landlord: %+v", mine)
	}
	wantError(t, e.put("/v1/me/tradesman-listing", obj{"services": []string{"plumbing"}, "business": landlordBusiness}, pending),
		http.StatusForbidden, "TRADESMEN_NOT_ELIGIBLE")
	if e.tradesmen("&q=Lloyd").Total != 0 {
		t.Fatal("a refused opt-in listed somebody")
	}
	wantStatus(t, e.get("/v1/me/tradesman-listing"), http.StatusUnauthorized)
}

// A verified landlord has no business profile: the opt-in collects the
// minimum one, lists it under every chosen service, lets the selection
// change, and removes it at once on opting out.
func TestTradesmenOptInWithoutAProfile(t *testing.T) {
	e := newEnv(t)
	landlord := e.as(devseed.LandlordEmail)
	mine := e.myTradesman(landlord)
	if !mine.Eligible || !mine.NeedsBusiness || mine.Profile != nil || mine.Listed || mine.Limits.Services != 20 {
		t.Fatalf("before: %+v", mine)
	}
	// Without the business details there is nothing to list.
	env := wantError(t, e.put("/v1/me/tradesman-listing", obj{"services": []string{"handyman"}}, landlord), http.StatusBadRequest, "VALIDATION_FAILED")
	if env.Error.Fields["business"] == "" {
		t.Fatalf("fields = %v", env.Error.Fields)
	}
	env = wantError(t, e.put("/v1/me/tradesman-listing", obj{"services": []string{"handyman"},
		"business": obj{"name": " ", "description": "", "country": "ZZ"}}, landlord), http.StatusBadRequest, "VALIDATION_FAILED")
	for _, f := range []string{"business.name", "business.description", "business.country"} {
		if env.Error.Fields[f] == "" {
			t.Fatalf("%s is not reported: %v", f, env.Error.Fields)
		}
	}

	rec := e.put("/v1/me/tradesman-listing", obj{"services": []string{"handyman", "plumbing", "handyman"}, "business": landlordBusiness}, landlord)
	wantStatus(t, rec, http.StatusOK)
	listed := decode[myTradesmanBody](t, rec)
	if !listed.Listed || listed.Profile == nil || listed.Profile.Kind != "service-providers" || !listed.Profile.Public ||
		listed.Profile.Slug != "lloyd-s-handyman-services" || codesOf(listed.Services) != "handyman,plumbing" {
		t.Fatalf("listed: %+v", listed)
	}
	slug := listed.Profile.Slug
	// Under every category it chose, and nowhere else.
	for query, want := range map[string]bool{
		"&service=handyman": true, "&service=plumbing": true, "&category=property-maintenance": true, "&category=plumbing-services": true,
		"&category=cleaning-services": false, "&service=electrical": false, "&q=upkeep": true, "&q=handyman": true,
		"&country=ZW": true, "&country=GB": false, "&category=property-maintenance&service=handyman": true,
	} {
		if got := e.tradesmen(query).has("service-providers", slug); got != want {
			t.Fatalf("%s: listed = %v, want %v", query, got, want)
		}
	}
	// The profile says what it offers, and takes an enquiry like any other.
	rec = e.get("/v1/directory/service-providers/" + slug)
	wantStatus(t, rec, http.StatusOK)
	detail := decode[struct {
		Profile struct {
			Name      string `json:"name"`
			Tradesman *struct {
				Services []offeredBody `json:"services"`
			} `json:"tradesman"`
		} `json:"profile"`
	}](t, rec).Profile
	if detail.Tradesman == nil || codesOf(detail.Tradesman.Services) != "handyman,plumbing" || detail.Tradesman.Services[0].Category.Label == "" {
		t.Fatalf("detail: %+v", detail)
	}
	wantStatus(t, e.post("/v1/business-enquiries", e.enquiry("service-providers", slug)), http.StatusCreated)
	for _, forbidden := range []string{"@example", "+263", "phone"} {
		if strings.Contains(rec.Body.String(), forbidden) {
			t.Fatalf("the public profile leaks contact details (%q)", forbidden)
		}
	}

	// The second time there is a profile: the business details are not
	// asked for and no second profile appears.
	mine = e.myTradesman(landlord)
	if mine.NeedsBusiness || !mine.Listed || mine.Profile == nil || mine.Profile.Slug != slug {
		t.Fatalf("after: %+v", mine)
	}
	rec = e.put("/v1/me/tradesman-listing", obj{"services": []string{"pest-control"}, "business": obj{"name": "Another name", "description": "x", "country": "ZW", "city": "harare"}}, landlord)
	wantStatus(t, rec, http.StatusOK)
	if got := decode[myTradesmanBody](t, rec); got.Profile.Slug != slug || codesOf(got.Services) != "pest-control" {
		t.Fatalf("changed: %+v", got)
	}
	if e.tradesmen("&service=handyman").has("service-providers", slug) || !e.tradesmen("&service=pest-control").has("service-providers", slug) {
		t.Fatal("the new selection is not what the directory shows")
	}
	if n := len(e.myProfiles(landlord)); n != 1 {
		t.Fatalf("the landlord manages %d profiles, want 1", n)
	}

	// Opting out: gone at once, the selection kept for next time.
	wantStatus(t, e.deleteReq("/v1/me/tradesman-listing", landlord), http.StatusNoContent)
	if e.tradesmen("&service=pest-control").has("service-providers", slug) {
		t.Fatal("an opted-out business is still listed")
	}
	rec = e.get("/v1/directory/service-providers/" + slug)
	wantStatus(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), `"tradesman":null`) {
		t.Fatal("the profile still says it is a tradesman")
	}
	mine = e.myTradesman(landlord)
	if mine.Listed || codesOf(mine.Services) != "pest-control" {
		t.Fatalf("opted out: %+v", mine)
	}
	wantStatus(t, e.deleteReq("/v1/me/tradesman-listing", landlord), http.StatusNoContent) // again: nothing to do
}

// A business that already has a public profile is listed with that one:
// an agency appears in the Tradesmen directory as its agency profile.
func TestTradesmenReuseTheExistingProfile(t *testing.T) {
	e := newEnv(t)
	owner := e.as(devseed.EstatesOwnerEmail)
	before := e.myProfiles(owner)
	mine := e.myTradesman(owner)
	if !mine.Eligible || mine.NeedsBusiness || mine.Profile == nil || mine.Profile.Kind != "agencies" || mine.Listed {
		t.Fatalf("before: %+v", mine)
	}
	rec := e.put("/v1/me/tradesman-listing", obj{"services": []string{"valuations", "office-cleaning"}}, owner)
	wantStatus(t, rec, http.StatusOK)
	got := decode[myTradesmanBody](t, rec)
	if got.Profile.Kind != "agencies" || got.Profile.Slug != mine.Profile.Slug {
		t.Fatalf("listed with %+v", got.Profile)
	}
	if !e.tradesmen("&category=architects-and-surveyors").has("agencies", mine.Profile.Slug) || !e.tradesmen("&service=office-cleaning").has("agencies", mine.Profile.Slug) {
		t.Fatal("the agency is not listed under what it chose")
	}
	if len(e.myProfiles(owner)) != len(before) {
		t.Fatal("opting in created a second profile for the agency")
	}
	// The ordinary service-providers directory is unchanged by it.
	if strings.Contains(e.get("/v1/directory/service-providers?page_size=48").Body.String(), mine.Profile.Slug) {
		t.Fatal("an agency appeared among the service-provider profiles")
	}
}

// Only an administrator's active services can be chosen.
func TestTradesmenSelectionIsValidated(t *testing.T) {
	e := newEnv(t)
	landlord, admin := e.as(devseed.LandlordEmail), e.asAdmin(devseed.PlatformAdminEmail)
	put := func(services any) map[string]string {
		t.Helper()
		return wantError(t, e.put("/v1/me/tradesman-listing", obj{"services": services, "business": landlordBusiness}, landlord),
			http.StatusBadRequest, "VALIDATION_FAILED").Error.Fields
	}
	if f := put([]string{}); f["services"] == "" {
		t.Fatalf("no service: %v", f)
	}
	if f := put([]string{"plumbing", "time-travel"}); f["services"] == "" {
		t.Fatalf("unknown service: %v", f)
	}
	if f := put([]string{"plumbing-services"}); f["services"] == "" { // a category is not a service
		t.Fatalf("a category: %v", f)
	}
	var many []string
	for _, c := range devseed.ServiceCatalogue() {
		for _, s := range c.Services {
			many = append(many, s[0])
		}
	}
	if f := put(many[:21]); f["services"] == "" {
		t.Fatalf("21 services: %v", f)
	}
	wantStatus(t, e.post("/v1/admin/reference/service_trades/geysers/deactivate", nil, admin), http.StatusOK)
	if f := put([]string{"geysers"}); f["services"] == "" {
		t.Fatalf("an inactive service: %v", f)
	}
	wantStatus(t, e.post("/v1/admin/reference/service_categories/security-services/deactivate", nil, admin), http.StatusOK)
	if f := put([]string{"cctv"}); f["services"] == "" {
		t.Fatalf("a service of an inactive category: %v", f)
	}
	if e.myTradesman(landlord).Profile != nil {
		t.Fatal("a refused opt-in created a business profile")
	}
}

// Deactivating a service or a category hides it everywhere, deletes
// nobody's selection, and reactivating brings everything back.
func TestTradesmenVisibilityFollowsTheCatalogue(t *testing.T) {
	e := newEnv(t)
	landlord, admin := e.as(devseed.LandlordEmail), e.asAdmin(devseed.PlatformAdminEmail)
	rec := e.put("/v1/me/tradesman-listing", obj{"services": []string{"cctv", "alarm-systems"}, "business": landlordBusiness}, landlord)
	wantStatus(t, rec, http.StatusOK)
	slug := decode[myTradesmanBody](t, rec).Profile.Slug
	count := func(category, service string) (int, int) {
		t.Helper()
		rec := e.get("/v1/tradesmen/services")
		wantStatus(t, rec, http.StatusOK)
		for _, c := range decode[struct {
			Categories []struct {
				Code     string `json:"code"`
				Count    int    `json:"count"`
				Services []struct {
					Code  string `json:"code"`
					Count int    `json:"count"`
				} `json:"services"`
			} `json:"categories"`
		}](t, rec).Categories {
			if c.Code != category {
				continue
			}
			for _, s := range c.Services {
				if s.Code == service {
					return c.Count, s.Count
				}
			}
			return c.Count, -1
		}
		return -1, -1
	}
	if c, s := count("security-services", "cctv"); c != 3 || s != 3 { // the landlord and the two sample businesses that fit cameras
		t.Fatalf("counts = %d, %d", c, s)
	}

	wantStatus(t, e.post("/v1/admin/reference/service_trades/cctv/deactivate", nil, admin), http.StatusOK)
	if _, s := count("security-services", "cctv"); s != -1 {
		t.Fatal("a deactivated service is still offered")
	}
	wantError(t, e.get("/v1/tradesmen?service=cctv"), http.StatusBadRequest, "VALIDATION_FAILED")
	page := e.tradesmen("&category=security-services")
	if page.offered("service-providers", slug) != "alarm-systems" {
		t.Fatalf("still listed by its other service, without the inactive one: %+v", page)
	}
	mine := e.myTradesman(landlord)
	if codesOf(mine.Services) != "alarm-systems,cctv" {
		t.Fatalf("the selection was not kept: %+v", mine.Services)
	}
	for _, s := range mine.Services {
		if s.Active == nil || *s.Active != (s.Code == "alarm-systems") {
			t.Fatalf("active flag of %s", s.Code)
		}
	}

	// The whole category: its services leave the drop-down too, and the
	// business, which now offers nothing active, is not listed at all.
	wantStatus(t, e.post("/v1/admin/reference/service_categories/security-services/deactivate", nil, admin), http.StatusOK)
	if c, _ := count("security-services", "alarm-systems"); c != -1 {
		t.Fatal("a deactivated category is still offered")
	}
	if strings.Contains(e.get("/v1/reference/service_trades").Body.String(), `"alarm-systems"`) || strings.Contains(e.get("/v1/reference/service_categories").Body.String(), `"security-services"`) {
		t.Fatal("the reference data still offers the deactivated category or its services")
	}
	wantError(t, e.get("/v1/tradesmen?category=security-services"), http.StatusBadRequest, "VALIDATION_FAILED")
	if e.tradesmen("").has("service-providers", slug) {
		t.Fatal("a business with no active service is still listed")
	}
	if !strings.Contains(e.get("/v1/directory/service-providers/"+slug).Body.String(), `"tradesman":null`) {
		t.Fatal("the profile still shows services")
	}

	// Back again: nothing was lost.
	wantStatus(t, e.post("/v1/admin/reference/service_categories/security-services/reactivate", nil, admin), http.StatusOK)
	wantStatus(t, e.post("/v1/admin/reference/service_trades/cctv/reactivate", nil, admin), http.StatusOK)
	if c, s := count("security-services", "cctv"); c != 3 || s != 3 { // the landlord and the two sample businesses that fit cameras
		t.Fatalf("after reactivating: %d, %d", c, s)
	}
	if !e.tradesmen("&service=cctv").has("service-providers", slug) {
		t.Fatal("reactivating did not bring the business back")
	}
}

// Categories and services are administered through the reference
// administration: created, changed, deactivated and reactivated by the
// administrators, never by anybody else, and every change is audited.
func TestTradesmenCatalogueAdministration(t *testing.T) {
	e := newEnv(t)
	for _, email := range []string{identity.SeedAdminEmail, devseed.PlatformAdminEmail} {
		admin := e.asAdmin(email)
		short := strings.Split(strings.Split(email, "@")[0], ".")[0] + fmt.Sprint(len(email))
		category, service := "pools-"+short, "pool-building-"+short
		wantStatus(t, e.post("/v1/admin/reference/service_categories", obj{"code": category, "label": "Swimming Pools", "description": "Building and looking after pools.", "sort_order": 95}, admin), http.StatusCreated)
		// A service needs its category.
		env := wantError(t, e.post("/v1/admin/reference/service_trades", obj{"code": service, "label": "Pool building"}, admin), http.StatusBadRequest, "VALIDATION_FAILED")
		if env.Error.Fields["parent_code"] == "" {
			t.Fatalf("fields = %v", env.Error.Fields)
		}
		wantError(t, e.post("/v1/admin/reference/service_trades", obj{"code": service, "label": "Pool building", "parent_code": "nowhere"}, admin), http.StatusBadRequest, "VALIDATION_FAILED")
		wantStatus(t, e.post("/v1/admin/reference/service_trades", obj{"code": service, "label": "Pool building", "parent_code": category}, admin), http.StatusCreated)
		wantError(t, e.post("/v1/admin/reference/service_trades", obj{"code": service, "label": "Again", "parent_code": category}, admin), http.StatusConflict, "REFERENCE_ITEM_EXISTS")
		if body := e.get("/v1/tradesmen/services").Body.String(); !strings.Contains(body, `"code":"`+category+`"`) || !strings.Contains(body, `"code":"`+service+`"`) {
			t.Fatalf("%s: the new category and service are not offered: %s", email, body)
		}
		wantStatus(t, e.patch("/v1/admin/reference/service_categories/"+category, obj{"label": "Pools and Spas"}, admin), http.StatusOK)
		wantStatus(t, e.patch("/v1/admin/reference/service_trades/"+service, obj{"label": "Pool construction", "parent_code": "building-and-construction"}, admin), http.StatusOK)
		wantStatus(t, e.post("/v1/admin/reference/service_trades/"+service+"/deactivate", nil, admin), http.StatusOK)
		wantStatus(t, e.post("/v1/admin/reference/service_trades/"+service+"/reactivate", nil, admin), http.StatusOK)
		rec := e.get("/v1/admin/reference/service_trades", admin)
		wantStatus(t, rec, http.StatusOK)
		if !strings.Contains(rec.Body.String(), `"code":"`+service+`","label":"Pool construction"`) {
			t.Fatalf("admin list: %s", rec.Body)
		}
		// Every change left an audit record naming the administrator.
		actions := map[string]int{}
		for _, ev := range e.audit.All() {
			if ev.TargetID == "service_trades/"+service || ev.TargetID == "service_categories/"+category {
				if ev.ActorUserID == nil || *ev.ActorUserID != e.userID(email) {
					t.Fatalf("audit actor = %v", ev.ActorUserID)
				}
				actions[ev.Action]++
			}
		}
		if len(actions) != 4 || actions["REFERENCE_ITEM_CREATED"] != 2 || actions["REFERENCE_ITEM_UPDATED"] != 2 {
			t.Fatalf("%s: audit = %v", email, actions)
		}
	}
	// Nobody else: not a support administrator, not a market administrator
	// (these rows belong to no market), not a signed-in professional.
	body := obj{"code": "not-allowed", "label": "Not allowed"}
	wantError(t, e.post("/v1/admin/reference/service_categories", body, e.asAdmin(devseed.SupportEmail)), http.StatusForbidden, "FORBIDDEN")
	wantError(t, e.post("/v1/admin/reference/service_categories", body, e.asAdmin(devseed.MarketAdminEmail)), http.StatusForbidden, "REFERENCE_MARKET_FORBIDDEN")
	if rec := e.post("/v1/admin/reference/service_categories", body, e.as(devseed.LandlordEmail)); rec.Code != http.StatusForbidden && rec.Code != http.StatusUnauthorized {
		t.Fatalf("a landlord creating a category: %d", rec.Code)
	}
	if strings.Contains(e.get("/v1/reference/service_categories").Body.String(), "not-allowed") {
		t.Fatal("a refused request created a category")
	}
}

// The service providers that existed before the Tradesmen directory are in
// it, each with the trade it had, and every service has a category.
func TestTradesmenExistingProvidersAreListed(t *testing.T) {
	e := newEnv(t)
	rec := e.get("/v1/directory/service-providers?page_size=48")
	wantStatus(t, rec, http.StatusOK)
	providers := decode[struct {
		Kind struct {
			Label         string `json:"label"`
			SingularLabel string `json:"singular_label"`
		} `json:"kind"`
		Items []struct {
			Slug  string `json:"slug"`
			Trade *struct {
				Code string `json:"code"`
			} `json:"trade"`
		} `json:"items"`
	}](t, rec)
	if providers.Kind.Label != "Tradesmen" || providers.Kind.SingularLabel != "Tradesman" || len(providers.Items) == 0 {
		t.Fatalf("service providers: %+v", providers.Kind)
	}
	// Every service provider, and the sample businesses of other kinds that
	// opted in (devseed.TradesmanSamples).
	all := e.tradesmen("")
	listed := map[string]bool{}
	for _, s := range devseed.TradesmanSamples() {
		listed[s.Profile] = true
	}
	if all.Total != len(listed) || all.Total <= len(providers.Items) {
		t.Fatalf("%d tradesmen, %d sample listings, %d service providers", all.Total, len(listed), len(providers.Items))
	}
	for _, p := range providers.Items {
		if p.Trade == nil {
			t.Fatalf("%s has no trade", p.Slug)
		}
		if !e.tradesmen("&service="+p.Trade.Code).has("service-providers", p.Slug) {
			t.Fatalf("%s is not listed under its trade %s", p.Slug, p.Trade.Code)
		}
	}
	// The trade filter of the old directory still works.
	wantStatus(t, e.get("/v1/directory/service-providers?trade=plumbing"), http.StatusOK)
	// Every service names an existing category.
	categories := map[string]bool{}
	for _, it := range decode[refSet](t, e.get("/v1/reference/service_categories")).Items {
		categories[it.Code] = true
	}
	services := decode[refSet](t, e.get("/v1/reference/service_trades")).Items
	if len(categories) != len(devseed.ServiceCatalogue()) || len(services) < 7 {
		t.Fatalf("%d categories, %d services", len(categories), len(services))
	}
	for _, it := range services {
		if it.ParentCode == nil || !categories[*it.ParentCode] {
			t.Fatalf("service %s has no category", it.Code)
		}
	}
	for _, name := range []string{"Building and Construction Services", "Security Services", "Interior Design", "Architects and Surveyors",
		"Plumbing Services", "Electrical Services", "Property Maintenance", "Landscaping and Gardening", "Cleaning Services"} {
		if !strings.Contains(e.get("/v1/reference/service_categories").Body.String(), `"label":"`+name+`"`) {
			t.Fatalf("category %q is not seeded", name)
		}
	}
	// Hosts stand apart from venues.
	if !strings.Contains(e.get("/v1/directory").Body.String(), `"code":"hosts","label":"Hosts","singular_label":"Host"`) {
		t.Fatal("the hosts directory is not labelled Hosts")
	}
}

// The three kinds of rental are told apart: by the month, by the night, by
// the hour. A venue is never among the ordinary rentals or the short stays.
func TestRentalKinds(t *testing.T) {
	e := newEnv(t)
	kinds := func(query string) map[string]int {
		t.Helper()
		rec := e.get("/v1/listings?page_size=48" + query)
		wantStatus(t, rec, http.StatusOK)
		out := map[string]int{}
		for _, it := range decode[struct {
			Items []struct {
				Deal struct {
					Code string `json:"code"`
				} `json:"deal"`
				Category struct {
					Code string `json:"code"`
				} `json:"category"`
				RentalKind *string `json:"rental_kind"`
			} `json:"items"`
		}](t, rec).Items {
			kind := "null"
			if it.RentalKind != nil {
				kind = *it.RentalKind
			}
			if (it.Deal.Code == "rent") == (kind == "null") {
				t.Fatalf("a %s listing has rental_kind %s", it.Deal.Code, kind)
			}
			if (it.Category.Code == "short-stay") != (kind == "short") {
				t.Fatalf("a %s listing has rental_kind %s", it.Category.Code, kind)
			}
			out[kind]++
		}
		return out
	}
	all := kinds("&deal=rent")
	if all["long"] == 0 || all["short"] == 0 || all["venue"] == 0 || all["null"] != 0 {
		t.Fatalf("the samples lack a kind of rental: %v", all)
	}
	for _, kind := range []string{"long", "short", "venue"} {
		got := kinds("&rental=" + kind)
		if len(got) != 1 || got[kind] != all[kind] {
			t.Fatalf("rental=%s: %v, want only %d %s", kind, got, all[kind], kind)
		}
		// It implies deal=rent, and says so in the same words with it.
		if with := kinds("&deal=rent&rental=" + kind); with[kind] != got[kind] {
			t.Fatalf("rental=%s with deal=rent: %v", kind, with)
		}
	}
	// A venue is a listing whose hourly hire is switched on, not any listing of
	// a type that could be: an office to let by the month is a long rental.
	rentals := decode[struct {
		Items []struct {
			PropertyType  struct{ Code string }   `json:"property_type"`
			RentalKind    *string                 `json:"rental_kind"`
			HourlyBooking *struct{ Enabled bool } `json:"hourly_booking"`
		} `json:"items"`
	}](t, e.get("/v1/listings?deal=rent&page_size=48"))
	offices := 0
	for _, it := range rentals.Items {
		on := it.HourlyBooking != nil && it.HourlyBooking.Enabled
		if (it.RentalKind != nil && *it.RentalKind == "venue") != on {
			t.Fatalf("a %s with hourly hire on=%v has rental_kind %v", it.PropertyType.Code, on, it.RentalKind)
		}
		if it.PropertyType.Code == "office" && !on {
			offices++
		}
	}
	if offices == 0 {
		t.Fatal("the samples have no office let by the month: the case is not covered")
	}
	// "let" is long and short together: every rental that is not a venue.
	if let := kinds("&rental=let"); len(let) != 2 || let["long"] != all["long"] || let["short"] != all["short"] {
		t.Fatalf("rental=let: %v of %v", let, all)
	}
	if sale := kinds("&deal=sale"); sale["null"] == 0 || len(sale) != 1 {
		t.Fatalf("for sale: %v", sale)
	}
	for _, query := range []string{"?rental=weekly", "?rental=long&deal=sale"} {
		env := wantError(t, e.get("/v1/listings"+query), http.StatusBadRequest, "VALIDATION_FAILED")
		if env.Error.Fields["rental"] == "" {
			t.Fatalf("%s: fields = %v", query, env.Error.Fields)
		}
	}
}
