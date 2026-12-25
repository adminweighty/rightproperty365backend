package app

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"rightproperty365.com/backend/internal/devseed"
	"rightproperty365.com/backend/internal/modules/accounts"
	"rightproperty365.com/backend/internal/modules/identity"
	"rightproperty365.com/backend/internal/modules/propertyrequests"
	"rightproperty365.com/backend/internal/platform/adminaudit"
)

type adminOrganisation struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Status         string `json:"status"`
	Members        int    `json:"members"`
	LiveListings   int    `json:"live_listings"`
	PublicProfiles int    `json:"public_profiles"`
	Suspension     *struct {
		Reason string `json:"reason"`
		By     string `json:"by"`
	} `json:"suspension"`
}

// Suspending an organisation takes its listings and profiles out of public
// view in one action; reinstating brings them back (API 0.72.0, BR-018).
func TestOrganisationSuspension(t *testing.T) {
	e := newEnv(t)
	admin := e.asAdmin(identity.SeedAdminEmail)
	support := e.asAdmin(devseed.SupportEmail)
	org := propertyrequests.SeedOrganisationID.String()
	base := "/v1/admin/organisations/" + org

	publicListings := func() int {
		t.Helper()
		rec := e.get("/v1/listings?page_size=1")
		wantStatus(t, rec, http.StatusOK)
		return decode[struct {
			Total int `json:"total"`
		}](t, rec).Total
	}

	rec := e.get(base, support)
	wantStatus(t, rec, http.StatusOK)
	before := decode[struct {
		Organisation adminOrganisation `json:"organisation"`
	}](t, rec).Organisation
	if before.Status != "ACTIVE" || before.LiveListings == 0 || before.PublicProfiles == 0 || before.Members == 0 || before.Suspension != nil {
		t.Fatalf("before: %+v", before)
	}
	listedBefore := publicListings()

	rec = e.get("/v1/admin/organisations?q="+strings.ToLower(before.Name[:5]), support)
	wantStatus(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), org) {
		t.Fatalf("search: %s", rec.Body)
	}
	wantError(t, e.get("/v1/admin/organisations?status=GONE", support), http.StatusBadRequest, "VALIDATION_FAILED")
	wantError(t, e.get("/v1/admin/organisations/"+uuid.NewString(), support), http.StatusNotFound, accounts.CodeOrganisationNotFound)

	// Reading is not acting; a reason is required; a customer may do neither.
	wantError(t, e.post(base+"/suspend", obj{"reason": "Fake listings"}, support), http.StatusForbidden, "FORBIDDEN")
	wantError(t, e.post(base+"/suspend", obj{"reason": " "}, admin), http.StatusBadRequest, "VALIDATION_FAILED")
	wantError(t, e.get("/v1/admin/organisations", browser(e.loginCookie(identity.SeedAgentEmail, seedPassword))), http.StatusForbidden, "FORBIDDEN")
	wantError(t, e.post(base+"/reinstate", obj{}, admin), http.StatusConflict, accounts.CodeOrganisationState)

	rec = e.post(base+"/suspend", obj{"reason": "Fake listings reported by three people"}, admin)
	wantStatus(t, rec, http.StatusOK)
	after := decode[struct {
		Organisation adminOrganisation `json:"organisation"`
	}](t, rec).Organisation
	if after.Status != "SUSPENDED" || after.PublicProfiles != 0 || after.Suspension == nil || after.Suspension.Reason != "Fake listings reported by three people" || after.Suspension.By == "" {
		t.Fatalf("after: %+v", after)
	}
	wantError(t, e.post(base+"/suspend", obj{"reason": "Again"}, admin), http.StatusConflict, accounts.CodeOrganisationState)

	// Its listings and its profile have left public view; nothing was deleted.
	if got := publicListings(); got != listedBefore-before.LiveListings {
		t.Fatalf("public listings: %d, want %d", got, listedBefore-before.LiveListings)
	}
	if after.LiveListings != before.LiveListings {
		t.Fatalf("the listings must stay as they are: %d, want %d", after.LiveListings, before.LiveListings)
	}
	rec = e.get("/v1/admin/organisations?status=SUSPENDED", support)
	wantStatus(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), org) {
		t.Fatalf("suspended filter: %s", rec.Body)
	}

	rec = e.post(base+"/reinstate", obj{"note": "Cleared after review"}, admin)
	wantStatus(t, rec, http.StatusOK)
	back := decode[struct {
		Organisation adminOrganisation `json:"organisation"`
	}](t, rec).Organisation
	if back.Status != "ACTIVE" || back.PublicProfiles != before.PublicProfiles || back.Suspension != nil {
		t.Fatalf("reinstated: %+v", back)
	}
	if got := publicListings(); got != listedBefore {
		t.Fatalf("public listings after reinstating: %d, want %d", got, listedBefore)
	}

	var actions []string
	for _, ev := range e.audit.All() {
		if ev.TargetID == org {
			actions = append(actions, ev.Action)
		}
	}
	slices.Sort(actions)
	if strings.Join(actions, ",") != adminaudit.ActionOrganisationReinstated+","+adminaudit.ActionOrganisationSuspended {
		t.Fatalf("audit: %v", actions)
	}
}
