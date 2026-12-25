package app

import (
	"net/http"
	"strings"
	"testing"

	"rightproperty365.com/backend/internal/devseed"
	"rightproperty365.com/backend/internal/modules/identity"
	"rightproperty365.com/backend/internal/modules/subscriptions"
)

type schedulePlan struct {
	ID          string  `json:"id"`
	Code        *string `json:"code"`
	Name        string  `json:"name"`
	Category    string  `json:"category"`
	UnitLabel   *string `json:"unit_label"`
	MinUnits    int     `json:"min_units"`
	MaxUnits    *int    `json:"max_units"`
	OfferEndsOn *string `json:"offer_ends_on"`
	Status      string  `json:"status"`
	Prices      []struct {
		Period string `json:"period"`
		Amount string `json:"amount"`
	} `json:"prices"`
}

func (p schedulePlan) price(period string) string {
	for _, pr := range p.Prices {
		if pr.Period == period {
			return pr.Amount
		}
	}
	return ""
}

func planByCode(t *testing.T, list []schedulePlan, code string) schedulePlan {
	t.Helper()
	for _, p := range list {
		if p.Code != nil && *p.Code == code {
			return p
		}
	}
	t.Fatalf("no plan %s", code)
	return schedulePlan{}
}

type scheduleSub struct {
	Subscription struct {
		ID        string  `json:"id"`
		Amount    string  `json:"amount"`
		Quantity  int     `json:"quantity"`
		UnitLabel *string `json:"unit_label"`
		Category  string  `json:"category"`
		Status    string  `json:"status"`
	} `json:"subscription"`
}

// The fees schedule (API 0.70.0): loading it writes every line as a plan and
// loading it again changes nothing; a plan priced per property is invoiced
// for the quantity asked for and, once a platform administrator records the
// payment, that quantity is the account's listing limit; plans of the other
// categories are held beside the listing plan.
func TestFeeScheduleEndToEnd(t *testing.T) {
	e := newEnv(t)
	platform := e.asAdmin(devseed.PlatformAdminEmail)
	support := e.asAdmin(devseed.SupportEmail)
	owner := browser(e.loginCookie(devseed.EstatesOwnerEmail, seedPassword))
	org := devseed.SampleEstates.ID.String()

	// A plan made by hand, to be retired by the load.
	wantStatus(t, e.post("/v1/admin/subscription-plans", obj{"name": "Old flat plan", "subscriber_kind": "ORGANISATION",
		"eligible_roles": []string{"AGENCY_OWNER"}, "prices": []obj{{"currency_code": "USD", "period": "QUARTERLY", "amount": "249"}}}, platform), http.StatusCreated)

	wantStatus(t, e.post("/v1/admin/subscription-plans/schedule", obj{}, support), http.StatusForbidden)
	type loaded struct {
		Schedule subscriptions.ScheduleResult `json:"schedule"`
	}
	rec := e.post("/v1/admin/subscription-plans/schedule", obj{"retire_others": true}, platform)
	wantStatus(t, rec, http.StatusOK)
	lines := len(subscriptions.Schedule())
	if got := decode[loaded](t, rec).Schedule; got.Created != lines || got.Updated != 0 || got.Retired < 1 {
		t.Fatalf("first load: %+v (want %d created, the hand-made plans retired)", got, lines)
	}
	rec = e.post("/v1/admin/subscription-plans/schedule", obj{"retire_others": true}, platform)
	wantStatus(t, rec, http.StatusOK)
	if got := decode[loaded](t, rec).Schedule; got.Created != 0 || got.Updated != lines || got.Retired != 0 {
		t.Fatalf("second load changes in place: %+v", got)
	}

	type pricing struct {
		Packages []schedulePlan `json:"packages"`
	}
	plans := decode[pricing](t, e.get("/v1/pricing")).Packages
	if len(plans) != lines {
		t.Fatalf("pricing lists %d plans, want %d", len(plans), lines)
	}
	starter := planByCode(t, plans, "AGENT_INDEPENDENT_STARTER")
	if starter.UnitLabel == nil || *starter.UnitLabel != "property" || starter.MinUnits != 1 || starter.MaxUnits == nil || *starter.MaxUnits != 4 ||
		starter.price("MONTHLY") != "15.00" || starter.price("TWO_MONTHS") != "28.50" || starter.price("QUARTERLY") != "40.50" {
		t.Fatalf("Independent Starter: %+v", starter)
	}
	if p := planByCode(t, plans, "TRADE_BASIC"); p.Category != "DIRECTORY" || p.UnitLabel != nil || p.price("MONTHLY") != "10.00" || p.price("YEARLY") != "100.00" {
		t.Fatalf("Tradesman Basic: %+v", p)
	}
	founding := planByCode(t, plans, "FOUNDING_AGENT")
	if founding.MinUnits != 15 || founding.price("QUARTERLY") != "24.00" || founding.OfferEndsOn == nil || *founding.OfferEndsOn != subscriptions.FoundingAgentDeadline {
		t.Fatalf("Founding Agent: %+v", founding)
	}

	// A quantity outside the tier is refused; inside, it is multiplied.
	growth := planByCode(t, plans, "AGENT_AGENCY_GROWTH")
	wantError(t, e.post("/v1/me/subscriptions", obj{"plan_id": growth.ID, "period": "MONTHLY", "organisation_id": org, "quantity": 3}, owner),
		http.StatusBadRequest, "VALIDATION_FAILED")
	wantError(t, e.post("/v1/me/subscriptions", obj{"plan_id": starter.ID, "period": "YEARLY", "organisation_id": org, "quantity": 3}, owner),
		http.StatusUnprocessableEntity, subscriptions.CodePriceNotAvailable)
	rec = e.post("/v1/me/subscriptions", obj{"plan_id": starter.ID, "period": "TWO_MONTHS", "organisation_id": org, "quantity": 3}, owner)
	wantStatus(t, rec, http.StatusCreated)
	sub := decode[scheduleSub](t, rec).Subscription
	if sub.Amount != "85.50" || sub.Quantity != 3 || sub.UnitLabel == nil || *sub.UnitLabel != "property" || sub.Category != "LISTINGS" {
		t.Fatalf("3 properties for 2 months: %+v", sub)
	}
	// A second listing plan cannot wait beside it; an add-on can.
	wantError(t, e.post("/v1/me/subscriptions", obj{"plan_id": growth.ID, "period": "MONTHLY", "organisation_id": org, "quantity": 15}, owner),
		http.StatusConflict, subscriptions.CodePendingExists)
	spotlight := planByCode(t, plans, "ADDON_SPOTLIGHT")
	rec = e.post("/v1/me/subscriptions", obj{"plan_id": spotlight.ID, "period": "ONE_OFF", "organisation_id": org, "quantity": 2}, owner)
	wantStatus(t, rec, http.StatusCreated)
	addon := decode[scheduleSub](t, rec).Subscription
	if addon.Amount != "30.00" || addon.Category != "ADDON" {
		t.Fatalf("2 spotlight posts: %+v", addon)
	}

	// Nothing starts until an administrator records the payment. A support
	// administrator cannot; a platform administrator can.
	approval := obj{"payment_reference": "BANK-70", "amount": "85.50", "received_on": e.now.Format("2006-01-02")}
	wantStatus(t, e.post("/v1/admin/subscriptions/"+sub.ID+"/approve", approval, support), http.StatusForbidden)
	wantError(t, e.post("/v1/admin/subscriptions/"+sub.ID+"/approve", obj{"payment_reference": "BANK-70", "amount": "80", "received_on": e.now.Format("2006-01-02")}, platform),
		http.StatusUnprocessableEntity, subscriptions.CodePaymentTooLow)
	wantStatus(t, e.post("/v1/admin/subscriptions/"+sub.ID+"/approve", approval, platform), http.StatusOK)

	// The listing limit is the 3 properties paid for, not the tier's 4.
	usage := decode[accountUsageBody](t, e.get("/v1/agent/organisations/"+org+"/package", owner)).market(t, "ZW")
	if usage.Package == nil || usage.Basis != "ASSIGNED" || usage.Limit == nil || *usage.Limit != 3 {
		t.Fatalf("the limit is the quantity paid for: %+v", usage)
	}

	// The subscriber sees the listing plan as current and the add-on beside it.
	mine := e.get("/v1/me/subscriptions", owner)
	wantStatus(t, mine, http.StatusOK)
	if body := mine.Body.String(); !strings.Contains(body, `"max_active_listings":3`) || !strings.Contains(body, `"extras":[{"id":"`+addon.ID) {
		t.Fatalf("my subscriptions: %s", body)
	}
	// The add-on, paid, starts at once and can be bought again while it runs.
	wantStatus(t, e.post("/v1/admin/subscriptions/"+addon.ID+"/approve",
		obj{"payment_reference": "BANK-71", "amount": "30.00", "received_on": e.now.Format("2006-01-02")}, platform), http.StatusOK)
	wantStatus(t, e.post("/v1/me/subscriptions", obj{"plan_id": spotlight.ID, "period": "ONE_OFF", "organisation_id": org}, owner), http.StatusCreated)
	// The listing plan is held once: a second request is refused.
	wantError(t, e.post("/v1/me/subscriptions", obj{"plan_id": growth.ID, "period": "MONTHLY", "organisation_id": org, "quantity": 15}, owner),
		http.StatusConflict, subscriptions.CodeActiveExists)
}

// A seeker can take a seeker plan and not an agent's; an offer that has
// ended is no longer shown or taken.
func TestFeeScheduleSeekersAndOffers(t *testing.T) {
	e := newEnv(t)
	platform := e.asAdmin(devseed.PlatformAdminEmail)
	c := newCast(e)
	seeker := c.as(identity.SeedConsumerEmail)
	wantStatus(t, e.post("/v1/admin/subscription-plans/schedule", obj{}, platform), http.StatusOK)

	type available struct {
		Plans []schedulePlan `json:"plans"`
	}
	plans := decode[available](t, e.get("/v1/me/subscription-plans", seeker)).Plans
	for _, p := range plans {
		if p.Category != "SEEKER" && p.Category != "CHECK" {
			t.Fatalf("a seeker is offered %s (%s)", p.Name, p.Category)
		}
	}
	plus := planByCode(t, plans, "SEEKER_FORTNIGHTLY_PLUS")
	rec := e.post("/v1/me/subscriptions", obj{"plan_id": plus.ID, "period": "FORTNIGHTLY", "market_code": "ZW"}, seeker)
	wantStatus(t, rec, http.StatusCreated)
	sub := decode[scheduleSub](t, rec).Subscription
	if sub.Amount != "14.00" || sub.Category != "SEEKER" {
		t.Fatalf("Fortnightly Plus: %+v", sub)
	}
	wantStatus(t, e.post("/v1/admin/subscriptions/"+sub.ID+"/approve",
		obj{"payment_reference": "BANK-72", "amount": "14", "received_on": e.now.Format("2006-01-02")}, platform), http.StatusOK)
	detail := e.get("/v1/me/subscriptions/"+sub.ID, seeker)
	wantStatus(t, detail, http.StatusOK)
	if want := `"ends_at":"` + e.now.AddDate(0, 0, 14).UTC().Format("2006-01-02"); !strings.Contains(detail.Body.String(), want) {
		t.Fatalf("two weeks from now (%s): %s", want, detail.Body.String())
	}

	// The Founding Agent offer, once its last day has passed.
	all := decode[struct {
		Packages []schedulePlan `json:"packages"`
	}](t, e.get("/v1/pricing")).Packages
	founding := planByCode(t, all, "FOUNDING_AGENT")
	wantStatus(t, e.patch("/v1/admin/subscription-plans/"+founding.ID, obj{"offer_ends_on": e.now.AddDate(0, 0, -1).Format("2006-01-02")}, platform), http.StatusOK)
	if body := e.get("/v1/pricing").Body.String(); strings.Contains(body, `"FOUNDING_AGENT"`) {
		t.Fatalf("an ended offer is still listed")
	}
	owner := browser(e.loginCookie(devseed.EstatesOwnerEmail, seedPassword))
	wantError(t, e.post("/v1/me/subscriptions", obj{"plan_id": founding.ID, "period": "QUARTERLY", "organisation_id": devseed.SampleEstates.ID.String(), "quantity": 15}, owner),
		http.StatusUnprocessableEntity, subscriptions.CodeOfferEnded)
}
