package app

import (
	"net/http"
	"strings"
	"testing"

	"rightproperty365.com/backend/internal/devseed"
	"rightproperty365.com/backend/internal/modules/identity"
	"rightproperty365.com/backend/internal/modules/packages"
)

// Pricing packages end to end (API 0.63.0): an administrator makes a package
// with a founding price; an agency's owner asks for it and is invoiced the
// founding price; when it is paid the agency holds the listing package that
// mirrors the plan, and a later change to the plan reaches it.
func TestPricingPackageEndToEnd(t *testing.T) {
	e := newEnv(t)
	finance := e.asAdmin(devseed.FinanceAdminEmail)
	owner := browser(e.loginCookie(devseed.EstatesOwnerEmail, seedPassword))
	org := devseed.SampleEstates.ID.String()

	type foundingBody struct {
		Enabled    bool `json:"enabled"`
		Places     int  `json:"places"`
		PlacesLeft int  `json:"places_left"`
		Taken      int  `json:"taken"`
		LockMonths int  `json:"lock_months"`
	}
	// The founding offer: off until an administrator switches it on.
	if f := decode[foundingBody](t, e.get("/v1/admin/founding-offer", finance)); f.Enabled || f.PlacesLeft != 0 {
		t.Fatalf("the offer starts off: %+v", f)
	}
	wantError(t, e.put("/v1/admin/founding-offer", obj{"places": -1}, finance), http.StatusBadRequest, "VALIDATION_FAILED")
	rec := e.put("/v1/admin/founding-offer", obj{"enabled": true, "places": 5, "lock_months": 12}, finance)
	wantStatus(t, rec, http.StatusOK)
	if f := decode[foundingBody](t, rec); !f.Enabled || f.PlacesLeft != 5 || f.LockMonths != 12 {
		t.Fatalf("offer: %+v", f)
	}

	// A package with a listing limit gets its listing package code from its name.
	type planBody struct {
		Plan struct {
			ID          string  `json:"id"`
			PackageCode *string `json:"package_code"`
		} `json:"plan"`
	}
	rec = e.post("/v1/admin/subscription-plans", obj{"name": "Agency 3", "subscriber_kind": "ORGANISATION", "eligible_roles": []string{"AGENCY_OWNER"},
		"features":   []obj{{"code": "MAX_ACTIVE_LISTINGS", "limit": 3}},
		"benefits":   []string{"Verified agency profile and badge"},
		"prices":     []obj{{"currency_code": "USD", "period": "QUARTERLY", "amount": "249", "founding_amount": "199"}},
		"sort_order": 1}, finance)
	wantStatus(t, rec, http.StatusCreated)
	plan := decode[planBody](t, rec).Plan
	if plan.PackageCode == nil || *plan.PackageCode != "AGENCY_3" {
		t.Fatalf("package code: %+v", plan)
	}

	// The public pricing lists it with its founding price and the places left.
	rec = e.get("/v1/pricing")
	wantStatus(t, rec, http.StatusOK)
	if body := rec.Body.String(); !strings.Contains(body, `"name":"Agency 3"`) || !strings.Contains(body, `"founding_amount":"199.00"`) ||
		!strings.Contains(body, `"places_left":5`) {
		t.Fatalf("pricing: %s", body)
	}

	// The agency's owner asks for it: invoiced the founding price, which holds a place.
	type subBody struct {
		Subscription struct {
			ID       string `json:"id"`
			Amount   string `json:"amount"`
			Founding bool   `json:"founding"`
			Status   string `json:"status"`
		} `json:"subscription"`
	}
	rec = e.post("/v1/me/subscriptions", obj{"plan_id": plan.ID, "period": "QUARTERLY", "organisation_id": org}, owner)
	wantStatus(t, rec, http.StatusCreated)
	sub := decode[subBody](t, rec).Subscription
	if sub.Amount != "199.00" || !sub.Founding {
		t.Fatalf("a founding invoice: %+v", sub)
	}
	if f := decode[foundingBody](t, e.get("/v1/admin/founding-offer", finance)); f.Taken != 1 || f.PlacesLeft != 4 {
		t.Fatalf("a waiting founding invoice holds a place: %+v", f)
	}

	// Paid: the agency holds the listing package made from the plan.
	wantStatus(t, e.post("/v1/admin/subscriptions/"+sub.ID+"/approve",
		obj{"payment_reference": "BANK-63", "amount": "199.00", "received_on": e.now.Format("2006-01-02")}, finance), http.StatusOK)
	usage := decode[accountUsageBody](t, e.get("/v1/agent/organisations/"+org+"/package", owner)).market(t, "ZW")
	if usage.Package == nil || usage.Package.Code != "AGENCY_3" || usage.Basis != "ASSIGNED" || usage.Limit == nil || *usage.Limit != 3 {
		t.Fatalf("the agency's package mirrors the plan: %+v", usage)
	}
	if f := decode[foundingBody](t, e.get("/v1/admin/founding-offer", finance)); f.Taken != 1 || f.PlacesLeft != 4 {
		t.Fatalf("the place is counted once, now as a member: %+v", f)
	}

	// The plan becomes unlimited: so does the agency's package.
	wantStatus(t, e.patch("/v1/admin/subscription-plans/"+plan.ID, obj{"features": []obj{{"code": "MAX_ACTIVE_LISTINGS", "limit": nil}}}, finance), http.StatusOK)
	usage = decode[accountUsageBody](t, e.get("/v1/agent/organisations/"+org+"/package", owner)).market(t, "ZW")
	if usage.Package == nil || usage.Package.Code != "AGENCY_3" || usage.Limit != nil || usage.AtLimit {
		t.Fatalf("after the plan became unlimited: %+v", usage)
	}
}

// With LISTING_PACKAGE_REQUIRED on, an organisation with no package in force
// cannot make a listing live; once it has one, the same listing is approved.
func TestListingNeedsAPackageWhenRequired(t *testing.T) {
	e := newEnv(t)
	admin := browser(e.admin())
	c := newCast(e)
	agentB := c.as(identity.SeedAgentBEmail)
	org := identity.SeedSecondOrganisationID.String()

	// No country default: an account with no assignment then has no package.
	list := decode[struct {
		Items []struct {
			ID        string `json:"id"`
			IsDefault bool   `json:"is_default"`
		} `json:"items"`
	}](t, e.get("/v1/admin/packages?market_code=ZW", admin))
	for _, p := range list.Items {
		if p.IsDefault {
			wantStatus(t, e.patch("/v1/admin/packages/"+p.ID, obj{"is_default": false}, admin), http.StatusOK)
		}
	}
	if u := decode[accountUsageBody](t, e.get("/v1/agent/organisations/"+org+"/package", agentB)).market(t, "ZW"); u.Package != nil {
		t.Fatalf("the organisation starts with no package: %+v", u)
	}

	listing := e.readyListing(agentB, "Needs a package")
	wantStatus(t, e.post("/v1/me/listings/"+listing.ID+"/submit", nil, agentB), http.StatusOK)

	packages.SetRequirePackage(true)
	t.Cleanup(func() { packages.SetRequirePackage(false) })
	rec := e.approveListing(admin, listing.ID)
	wantStatus(t, rec, http.StatusConflict)
	if body := rec.Body.String(); !strings.Contains(body, packages.CodePackageRequired) || !strings.Contains(body, "Zimbabwe") ||
		!strings.Contains(body, identity.SeedSecondOrganisationName) {
		t.Fatalf("the refusal names the rule, the country and the agency: %s", body)
	}
	if still := quotaListing(t, e.get("/v1/me/listings/"+listing.ID, agentB)); still.Status != "PENDING_REVIEW" {
		t.Fatalf("a refused approval changed the listing: %s", still.Status)
	}

	// With a package, the same listing goes live.
	room := e.createPackage(admin, "ROOM", 5)
	e.assign(admin, "organisations/"+org, room.ID)
	wantStatus(t, e.approveListing(admin, listing.ID), http.StatusOK)
}
