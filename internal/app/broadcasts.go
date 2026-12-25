package app

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"rightproperty365.com/backend/internal/modules/inapp"
	"rightproperty365.com/backend/internal/modules/listings"
	"rightproperty365.com/backend/internal/platform/outbox"
)

// BroadcastInterval is how often the queued announcements are sent.
const BroadcastInterval = 5 * time.Second

// RunBroadcasts sends the administrators' announcements in this process
// (the worker's job; the in-memory development API runs it itself).
func RunBroadcasts(ctx context.Context, inbox *inapp.Service) {
	inbox.RunBroadcasts(ctx, BroadcastInterval)
}

// NewListingNotices handles LISTING_APPROVED (after the advertiser's own
// notice): the approval of a new listing, not of an edit and not of a
// relist, tells everybody signed in on the app that a property was listed
// (API 0.65.0). The text is the listing's public title and place.
//
// The notification's source is the outbox event, the same as the
// advertiser's "published" notice: a notification is unique per (source,
// recipient), so the advertiser keeps that one notice and does not also get
// "New property listed" for their own listing.
func NewListingNotices(inbox *inapp.Service, store listings.Store, place func(ctx context.Context, id uuid.UUID) string, logger *slog.Logger) outbox.Handler {
	return outbox.HandlerFunc(func(ctx context.Context, ev outbox.Event) error {
		var p listings.ReviewEventPayload
		if err := json.Unmarshal(ev.Payload, &p); err != nil {
			return outbox.Permanent(fmt.Errorf("new listing notice: %w", err))
		}
		if p.ReviewKind != listings.ReviewKindNew || p.Relist {
			return nil
		}
		records, err := store.ByIDs(ctx, []uuid.UUID{p.ListingID})
		if err != nil {
			return err
		}
		if len(records) == 0 || records[0].Slug == "" {
			// Removed since: there is nothing to open.
			return nil
		}
		r := records[0]
		where := ""
		if place != nil {
			where = place(ctx, r.ID)
		}
		n, err := inbox.NotifyNewListing(ctx, ev.ID, uuid.Nil, r.Title, where, "/listings/"+r.Slug)
		if err != nil {
			return err
		}
		logger.InfoContext(ctx, "new listing notice sent", slog.String("listing_id", r.ID.String()), slog.Int("recipients", n))
		return nil
	})
}
