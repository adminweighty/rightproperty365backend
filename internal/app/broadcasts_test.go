package app

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"rightproperty365.com/backend/internal/modules/identity"
	"rightproperty365.com/backend/internal/modules/inapp"
	"rightproperty365.com/backend/internal/modules/listings"
	"rightproperty365.com/backend/internal/platform/outbox"
)

type broadcastList struct {
	Items []struct {
		ID            string  `json:"id"`
		Title         string  `json:"title"`
		Body          string  `json:"body"`
		Link          string  `json:"link"`
		Status        string  `json:"status"`
		CreatedByName string  `json:"created_by_name"`
		Recipients    int     `json:"recipients"`
		SentAt        *string `json:"sent_at"`
	} `json:"items"`
	Total       int            `json:"total"`
	PushEnabled bool           `json:"push_enabled"`
	Limits      map[string]int `json:"limits"`
}

// Announcements: administrators only; what is written is validated; the
// worker's run gives it to the people signed in on the app.
func TestAdminBroadcasts(t *testing.T) {
	e := newEnv(t)
	agent := browser(e.loginCookie(identity.SeedAgentEmail, seedPassword))
	admin := browser(e.adminLogin(identity.SeedAdminEmail, seedPassword))
	wantError(t, e.get("/v1/admin/notifications/broadcasts", agent), http.StatusForbidden, "FORBIDDEN")
	wantError(t, e.post("/v1/admin/notifications/broadcasts", obj{"title": "Hello", "body": "World"}, agent), http.StatusForbidden, "FORBIDDEN")
	wantError(t, e.post("/v1/admin/notifications/broadcasts", obj{"title": "", "body": "World", "link": "//evil.test"}, admin),
		http.StatusBadRequest, "VALIDATION_FAILED")

	// The agent has the app.
	wantStatus(t, e.post("/v1/me/devices", device("fcm-token-agent-0077"), agent), http.StatusCreated)

	rec := e.post("/v1/admin/notifications/broadcasts", obj{"title": "Open day on Saturday", "body": "Meet the agents in Harare.", "link": "/listings"}, admin)
	wantStatus(t, rec, http.StatusCreated)
	created := decode[map[string]any](t, rec)
	if created["status"] != inapp.BroadcastQueued || created["link"] != "/listings" {
		t.Fatalf("created = %+v", created)
	}
	if _, err := e.inboxSvc.ProcessBroadcasts(context.Background()); err != nil {
		t.Fatal(err)
	}
	list := decode[broadcastList](t, e.get("/v1/admin/notifications/broadcasts", admin))
	if list.Total != 1 || len(list.Items) != 1 || list.Items[0].Status != inapp.BroadcastSent || list.Items[0].Recipients != 1 ||
		list.Items[0].SentAt == nil || list.Items[0].CreatedByName == "" || !list.PushEnabled || list.Limits["title"] != inapp.MaxTitleRunes {
		t.Fatalf("list = %+v", list)
	}
	page := decode[notificationPage](t, e.get("/v1/me/notifications", agent))
	if page.Total != 1 || page.Items[0].Type != inapp.TypeAnnouncement || page.Items[0].Title != "Open day on Saturday" || page.Items[0].Link != "/listings" {
		t.Fatalf("the agent's inbox = %+v", page)
	}
}

// The approval of a new listing tells the people on the app; the approval of
// an edit or of a relist tells nobody.
func TestNewListingNotices(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	consumer := browser(e.loginCookie(identity.SeedConsumerEmail, seedPassword))
	wantStatus(t, e.post("/v1/me/devices", device("fcm-token-consumer-0001"), consumer), http.StatusCreated)

	records, err := e.listings.AllPublished(ctx, time.Now())
	if err != nil || len(records) == 0 {
		t.Fatalf("a published sample listing: %v", err)
	}
	listing := records[0]
	h := NewListingNotices(e.inboxSvc, e.listings, func(context.Context, uuid.UUID) string { return "Borrowdale" },
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	event := func(kind string, relist bool) outbox.Event {
		raw, _ := json.Marshal(listings.ReviewEventPayload{ListingID: listing.ID, ReviewKind: kind, Relist: relist, OccurredAt: time.Now()})
		return outbox.Event{ID: uuid.New(), Type: listings.EventListingApproved, Payload: raw}
	}
	for _, ev := range []outbox.Event{event(listings.ReviewKindNew, true), event("EDIT", false)} {
		if err := h.Handle(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	if page := decode[notificationPage](t, e.get("/v1/me/notifications", consumer)); page.Total != 0 {
		t.Fatalf("a relist or an edit told somebody: %+v", page)
	}
	ev := event(listings.ReviewKindNew, false)
	for range 2 { // redelivered: still one
		if err := h.Handle(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	page := decode[notificationPage](t, e.get("/v1/me/notifications", consumer))
	if page.Total != 1 || page.Items[0].Type != inapp.TypeNewListing || page.Items[0].Title != "New property listed" ||
		page.Items[0].Link != "/listings/"+listing.Slug {
		t.Fatalf("the consumer's inbox = %+v", page)
	}
	// A listing that is gone, and a payload that is not one.
	gone, _ := json.Marshal(listings.ReviewEventPayload{ListingID: uuid.New(), ReviewKind: listings.ReviewKindNew})
	if err := h.Handle(ctx, outbox.Event{ID: uuid.New(), Payload: gone}); err != nil {
		t.Fatal(err)
	}
	if err := h.Handle(ctx, outbox.Event{ID: uuid.New(), Payload: []byte("{")}); !outbox.IsPermanent(err) {
		t.Fatalf("a broken payload: %v", err)
	}
}
