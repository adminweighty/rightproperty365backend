package app

import (
	"net/http"
	"testing"

	"rightproperty365.com/backend/internal/modules/identity"
	"rightproperty365.com/backend/internal/modules/listings"
	"rightproperty365.com/backend/internal/platform/config"
)

// LISTING_AUTO_APPROVE: a listing sent for review is published at once, by
// the system, with the events a reviewer's approval writes; so are the
// changes to a published listing. Nothing claims a person reviewed it.
func TestListingAutoApprove(t *testing.T) {
	e := newEnvWithConfig(t, func(c *config.Config) { c.ListingAutoApprove = true })
	agent := browser(e.loginCookie(identity.SeedAgentEmail, seedPassword))

	l := e.readyListing(agent, "Auto approved house in Borrowdale")
	path := "/v1/me/listings/" + l.ID
	l = managedOf(t, e.post(path+"/submit", nil, agent), http.StatusOK)
	if l.Status != "PUBLISHED" {
		t.Fatalf("submitted with automatic approval: %s", l.Status)
	}
	last := l.Timeline[len(l.Timeline)-1]
	if last.ActorUserID != nil {
		t.Fatalf("the approval names a person: %+v", last)
	}
	events := e.outboxTypes(l.ID)
	if !contains(events, listings.EventListingApproved) || !contains(events, listings.EventListingPublished) {
		t.Fatalf("events: %v", events)
	}
	public := decode[struct{ Listing listings.Listing }](t, e.get("/v1/listings/"+l.Slug)).Listing
	if public.Title != "Auto approved house in Borrowdale" || len(public.Photos) != 1 || public.Verification.ListingReviewed {
		t.Fatalf("public: %q, %d photos, reviewed %v", public.Title, len(public.Photos), public.Verification.ListingReviewed)
	}
	// Nothing waits in the reviewers' queue.
	admin := e.adminLogin(identity.SeedAdminEmail, seedPassword)
	if queue := decode[queueBody](t, e.get("/v1/admin/listings", withCookie(admin))); queue.has(l.ID) {
		t.Fatal("the listing is in the review queue")
	}

	// Changes to the published listing go live the same way.
	managedOf(t, e.patch(path, obj{"title": "Auto approved garden house in Borrowdale"}, agent), http.StatusOK)
	l = managedOf(t, e.post(path+"/submit", nil, agent), http.StatusOK)
	if l.Status != "PUBLISHED" {
		t.Fatalf("after the edit: %s", l.Status)
	}
	if got := decode[struct{ Listing listings.Listing }](t, e.get("/v1/listings/"+l.Slug)).Listing; got.Title != "Auto approved garden house in Borrowdale" {
		t.Fatalf("the public title after the edit: %q", got.Title)
	}

	// Off (the default): the listing waits for a reviewer.
	off := newEnv(t)
	agent = browser(off.loginCookie(identity.SeedAgentEmail, seedPassword))
	w := off.readyListing(agent, "Waiting house in Borrowdale")
	if w = managedOf(t, off.post("/v1/me/listings/"+w.ID+"/submit", nil, agent), http.StatusOK); w.Status != "PENDING_REVIEW" {
		t.Fatalf("without automatic approval: %s", w.Status)
	}
}
