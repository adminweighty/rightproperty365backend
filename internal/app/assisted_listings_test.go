package app

import (
	"net/http"
	"testing"

	"github.com/google/uuid"

	"rightproperty365.com/backend/internal/devseed"
	"rightproperty365.com/backend/internal/modules/assist"
	"rightproperty365.com/backend/internal/modules/identity"
	"rightproperty365.com/backend/internal/modules/listings"
	"rightproperty365.com/backend/internal/modules/propertyrequests"
	"rightproperty365.com/backend/internal/platform/adminaudit"
	"rightproperty365.com/backend/internal/platform/httpx"
)

type assistedAccount struct {
	ID            string  `json:"id"`
	Email         string  `json:"email"`
	CanList       bool    `json:"can_list"`
	Reason        *string `json:"reason"`
	DirectOwner   bool    `json:"direct_owner"`
	Organisations []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Role string `json:"role"`
	} `json:"organisations"`
}

func (e *env) assisted(target uuid.UUID) []adminaudit.Event {
	var out []adminaudit.Event
	for _, ev := range e.audit.All() {
		if ev.Action == adminaudit.ActionListingAssisted && ev.TargetID == target.String() {
			out = append(out, ev)
		}
	}
	return out
}

// An administrator uploads a listing for an advertiser who needs help (API
// 0.69.0): the listing is the advertiser's, made under the advertiser's own
// rules, and the change is in the administrators' audit trail.
func TestAssistedListingForADirectOwner(t *testing.T) {
	e := newEnv(t)
	finance := e.asAdmin(devseed.FinanceAdminEmail)
	seller := devseed.SellerID
	base := "/v1/admin/assisted/" + seller.String()

	// Finding the account.
	rec := e.get("/v1/admin/assisted-accounts?q=grace", finance)
	wantStatus(t, rec, http.StatusOK)
	page := decode[struct {
		Items []assistedAccount `json:"items"`
		Total int               `json:"total"`
	}](t, rec)
	if page.Total != 1 || len(page.Items) != 1 || page.Items[0].ID != seller.String() || !page.Items[0].CanList || !page.Items[0].DirectOwner {
		t.Fatalf("search: %s", rec.Body)
	}
	wantError(t, e.get("/v1/admin/assisted-accounts?page_size=500", finance), http.StatusBadRequest, httpx.CodeValidationFailed)

	rec = e.get(base, finance)
	wantStatus(t, rec, http.StatusOK)
	acct := decode[struct {
		Account assistedAccount `json:"account"`
	}](t, rec).Account
	if !acct.CanList || !acct.DirectOwner || acct.Reason != nil || acct.Email != devseed.SellerEmail {
		t.Fatalf("account: %s", rec.Body)
	}

	// Creating, editing and reading the listing as the seller would.
	created := managedOf(t, e.post(base+"/listings", obj{"title": "A cottage listed with help", "country": "ZW"}, finance), http.StatusCreated)
	edited := managedOf(t, e.patch(base+"/listings/"+created.ID, obj{"deal": "sale", "city": "harare"}, finance), http.StatusOK)
	if edited.Content.Deal == nil || *edited.Content.Deal != "sale" {
		t.Fatalf("edited: %+v", edited.Content)
	}
	wantStatus(t, e.get(base+"/listings", finance), http.StatusOK)

	// The listing is the seller's own: they see it in their account.
	sellerCookie := browser(e.loginCookie(devseed.SellerEmail, seedPassword))
	own := managedOf(t, e.get("/v1/me/listings/"+created.ID, sellerCookie), http.StatusOK)
	if own.ID != created.ID || own.Status != listings.StatusDraft {
		t.Fatalf("the seller's view: %+v", own)
	}
	record, err := e.listings.ByIDs(t.Context(), []uuid.UUID{uuid.MustParse(created.ID)})
	if err != nil || len(record) != 1 || record[0].SellerUserID == nil || *record[0].SellerUserID != seller {
		t.Fatalf("the listing's owner: %+v %v", record, err)
	}

	// Both changes are audited with the administrator as the actor; reads are not.
	events := e.assisted(seller)
	if len(events) != 2 {
		t.Fatalf("audit events: %+v", events)
	}
	for i, op := range []string{"POST /listings", "PATCH /listings/{id}"} {
		ev := events[i]
		if ev.ActorUserID == nil || *ev.ActorUserID == seller || ev.TargetType != adminaudit.TargetUser ||
			ev.After["operation"] != op || ev.After["listing_id"] != created.ID {
			t.Fatalf("audit event %d: %+v", i, ev)
		}
	}

	// A failed change is not audited.
	wantStatus(t, e.patch(base+"/listings/"+created.ID, obj{"bedrooms": -4}, finance), http.StatusBadRequest)
	if got := len(e.assisted(seller)); got != 2 {
		t.Fatalf("a refused change was audited: %d events", got)
	}

	wantStatus(t, e.del(base+"/listings/"+created.ID, nil, finance), http.StatusNoContent)
	if got := len(e.assisted(seller)); got != 3 {
		t.Fatalf("the deletion was not audited: %d events", got)
	}
}

// Acting for an agent gives the administrator what the agent has, no more.
func TestAssistedListingForAnAgent(t *testing.T) {
	e := newEnv(t)
	admin := e.asAdmin(devseed.PlatformAdminEmail)
	base := "/v1/admin/assisted/" + identity.SeedAgentUserID.String()

	rec := e.get(base, admin)
	wantStatus(t, rec, http.StatusOK)
	acct := decode[struct {
		Account assistedAccount `json:"account"`
	}](t, rec).Account
	if !acct.CanList || len(acct.Organisations) == 0 || acct.Organisations[0].ID != devseed.SampleEstates.ID.String() {
		t.Fatalf("account: %s", rec.Body)
	}

	created := managedOf(t, e.post(base+"/listings", obj{"title": "An office listed with help", "country": "ZW",
		"organisation_id": devseed.SampleEstates.ID.String()}, admin), http.StatusCreated)
	record, err := e.listings.ByIDs(t.Context(), []uuid.UUID{uuid.MustParse(created.ID)})
	if err != nil || len(record) != 1 || record[0].OrganisationID == nil || *record[0].OrganisationID != devseed.SampleEstates.ID ||
		record[0].AgentUserID == nil || *record[0].AgentUserID != identity.SeedAgentUserID {
		t.Fatalf("the listing's organisation and agent: %+v %v", record, err)
	}
	// The agent's own draft is reachable; the direct seller's listing is not,
	// and neither is an organisation the agent does not belong to.
	wantStatus(t, e.get(base+"/listings/"+devseed.DraftListingID.String(), admin), http.StatusOK)
	wantError(t, e.get(base+"/listings/"+propertyrequests.SeedListingID(6).String(), admin), http.StatusNotFound, listings.CodeListingNotFound)
	wantError(t, e.post(base+"/listings", obj{"title": "x", "country": "ZW", "organisation_id": uuid.NewString()}, admin),
		http.StatusForbidden, httpx.CodeForbidden)
}

func TestAssistedListingsRefusals(t *testing.T) {
	e := newEnv(t)
	seller := "/v1/admin/assisted/" + devseed.SellerID.String()
	body := obj{"title": "A new listing", "country": "ZW"}

	// Only SUPER_ADMIN, PLATFORM_ADMIN and FINANCE_ADMIN, in an admin session.
	wantError(t, e.post(seller+"/listings", body), http.StatusUnauthorized, httpx.CodeUnauthenticated)
	for _, email := range []string{devseed.SupportEmail, devseed.ModeratorEmail, devseed.ContentAdminEmail} {
		as := e.asAdmin(email)
		wantError(t, e.get("/v1/admin/assisted-accounts", as), http.StatusForbidden, httpx.CodeForbidden)
		wantError(t, e.get(seller, as), http.StatusForbidden, httpx.CodeForbidden)
		wantError(t, e.post(seller+"/listings", body, as), http.StatusForbidden, httpx.CodeForbidden)
	}
	customer := browser(e.loginCookie(identity.SeedAgentEmail, seedPassword))
	wantError(t, e.post(seller+"/listings", body, customer), http.StatusForbidden, httpx.CodeForbidden)
	wantStatus(t, e.get(seller+"/listings", e.asAdmin(identity.SeedAdminEmail)), http.StatusOK)

	admin := e.asAdmin(devseed.PlatformAdminEmail)
	// No such account.
	wantError(t, e.get("/v1/admin/assisted/"+uuid.NewString(), admin), http.StatusNotFound, assist.CodeAccountNotFound)
	wantError(t, e.post("/v1/admin/assisted/not-an-id/listings", body, admin), http.StatusNotFound, assist.CodeAccountNotFound)
	// An administrator's account, the caller's own included.
	wantError(t, e.post("/v1/admin/assisted/"+identity.SeedAdminUserID.String()+"/listings", body, admin), http.StatusForbidden, assist.CodeAccountIsAdmin)
	// A customer who lists nothing: the summary says why, the routes refuse.
	rec := e.get("/v1/admin/assisted/"+identity.SeedConsumerUserID.String(), admin)
	wantStatus(t, rec, http.StatusOK)
	acct := decode[struct {
		Account assistedAccount `json:"account"`
	}](t, rec).Account
	if acct.CanList || acct.Reason == nil {
		t.Fatalf("a customer's account: %s", rec.Body)
	}
	wantError(t, e.post("/v1/admin/assisted/"+identity.SeedConsumerUserID.String()+"/listings", body, admin), http.StatusConflict, assist.CodeAccountCannot)
	// A suspended account.
	wantStatus(t, e.post("/v1/admin/users/"+devseed.SellerID.String()+"/suspend", obj{"reason": "Asked customers for a deposit before any viewing."}, admin), http.StatusOK)
	wantError(t, e.post(seller+"/listings", body, admin), http.StatusConflict, assist.CodeAccountNotActive)
	if got := len(e.assisted(devseed.SellerID)); got != 0 {
		t.Fatalf("refused requests were audited: %d", got)
	}
}
