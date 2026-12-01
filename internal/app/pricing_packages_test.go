package app

import (
	"net/http"
	"strings"
	"testing"

	"rightproperty365.com/backend/internal/devseed"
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
