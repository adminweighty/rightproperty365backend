package inapp

import (
	"context"
	"log/slog"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Broadcasts (API 0.65.0): a notification an administrator writes, sent to
// everybody who is signed in on the app (ANNOUNCEMENT), and the notice of a
// newly approved listing (NEW_LISTING), sent the same way.
//
// Both are ordinary notifications: one inbox item per recipient, pushed to
// their devices with push consent through the push sender, and switched off
// per person in the notification preferences. A recipient is a user with at
// least one registered device: somebody who is not signed in on the app has
// no device and gets nothing.

// Broadcast statuses.
const (
	BroadcastQueued = "QUEUED"
	BroadcastSent   = "SENT"
)

// DefaultBroadcastLink is where an announcement without a link opens.
const DefaultBroadcastLink = "/account/notifications"

// MaxLinkLength is the longest link of a notification (the table's rule).
const MaxLinkLength = 300

// Broadcast is one announcement an administrator sent.
type Broadcast struct {
	ID            uuid.UUID
	Title         string
	Body          string
	Link          string
	Status        string
	CreatedBy     uuid.UUID
	CreatedByName string
	CreatedAt     time.Time
	// Recipients is how many people got the inbox item (set when SENT). It is
	// not a count of devices reached or of people who saw it.
	Recipients int
	SentAt     *time.Time
}

// BroadcastInput is what an administrator writes.
type BroadcastInput struct {
	Title string
	Body  string
	Link  string
}

// plainLine reports what is wrong with a line of notification text.
func plainLine(s string, maxRunes int) string {
	switch {
	case s == "":
		return "is required"
	case utf8.RuneCountInString(s) > maxRunes:
		return "is too long"
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return "must be one line of plain text"
		}
	}
	return ""
}

// checkLink reports what is wrong with a link (a path inside the app).
func checkLink(link string) string {
	switch {
	case !strings.HasPrefix(link, "/") || strings.HasPrefix(link, "//"):
		return "must be a path that starts with /, for example /listings"
	case len(link) > MaxLinkLength:
		return "is too long"
	case strings.ContainsAny(link, " \t\r\n\\"):
		return "must not contain spaces"
	}
	return ""
}

// Announce stores an administrator's announcement, QUEUED: ProcessBroadcasts
// (the worker) sends it.
func (s *Service) Announce(ctx context.Context, actor uuid.UUID, actorName string, in BroadcastInput) (Broadcast, error) {
	title, body, link := strings.TrimSpace(in.Title), strings.TrimSpace(in.Body), strings.TrimSpace(in.Link)
	if link == "" {
		link = DefaultBroadcastLink
	}
	fields := map[string]string{}
	if p := plainLine(title, MaxTitleRunes); p != "" {
		fields["title"] = p
	}
	if p := plainLine(body, MaxBodyRunes); p != "" {
		fields["body"] = p
	}
	if p := checkLink(link); p != "" {
		fields["link"] = p
	}
	if len(fields) > 0 {
		return Broadcast{}, &ValidationError{Fields: fields}
	}
	b := Broadcast{ID: uuid.New(), Title: title, Body: body, Link: link, Status: BroadcastQueued,
		CreatedBy: actor, CreatedByName: clip(strings.TrimSpace(actorName), 200), CreatedAt: s.now().UTC()}
	if err := s.store.CreateBroadcast(ctx, b); err != nil {
		return Broadcast{}, err
	}
	s.logger.InfoContext(ctx, "announcement queued", slog.String("broadcast_id", b.ID.String()), slog.String("actor_user_id", actor.String()))
	return b, nil
}

// BroadcastPage is one page of the announcements, newest first.
type BroadcastPage struct {
	Items []Broadcast
	Page  int
	Total int
}

// Broadcasts returns a page (1-based) of the announcements.
func (s *Service) Broadcasts(ctx context.Context, page int) (BroadcastPage, error) {
	items, total, err := s.store.Broadcasts(ctx, (page-1)*PageSize, PageSize)
	if err != nil {
		return BroadcastPage{}, err
	}
	return BroadcastPage{Items: items, Page: page, Total: total}, nil
}

// fanOut creates the notification of one source for every app user except
// skip, and returns how many people have it. It is safe to run again: a
// notification is unique per (source, recipient).
func (s *Service) fanOut(ctx context.Context, d Draft, skip uuid.UUID) (int, error) {
	users, err := s.store.DeviceUserIDs(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, u := range users {
		if u == skip {
			continue
		}
		d.UserID = u
		if _, _, err := s.Notify(ctx, d); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// ProcessBroadcasts sends the queued announcements and returns how many it
// finished. An announcement interrupted half way is finished on the next run.
func (s *Service) ProcessBroadcasts(ctx context.Context) (int, error) {
	queued, err := s.store.QueuedBroadcasts(ctx, 20)
	if err != nil {
		return 0, err
	}
	done := 0
	for _, b := range queued {
		n, err := s.fanOut(ctx, Draft{SourceEventID: b.ID, Type: TypeAnnouncement, Title: b.Title, Body: b.Body, Link: b.Link}, uuid.Nil)
		if err != nil {
			return done, err
		}
		if err := s.store.FinishBroadcast(ctx, b.ID, n, s.now().UTC()); err != nil {
			return done, err
		}
		s.logger.InfoContext(ctx, "announcement sent", slog.String("broadcast_id", b.ID.String()), slog.Int("recipients", n))
		done++
	}
	return done, nil
}

// RunBroadcasts sends the queued announcements every interval until ctx ends.
func (s *Service) RunBroadcasts(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if _, err := s.ProcessBroadcasts(ctx); err != nil && ctx.Err() == nil {
			s.logger.Error("sending announcements failed", slog.String("error", err.Error()))
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// NotifyNewListing tells every app user (except skip, the advertiser, when
// known) that a listing went live. title and place are the listing's public
// title and place; link is its public page.
func (s *Service) NotifyNewListing(ctx context.Context, sourceEventID, skip uuid.UUID, title, place, link string) (int, error) {
	body := strings.TrimSpace(title)
	if place = strings.TrimSpace(place); place != "" {
		if body != "" {
			body += ", "
		}
		body += place
	}
	if body == "" {
		body = "A new property was listed."
	}
	return s.fanOut(ctx, Draft{SourceEventID: sourceEventID, Type: TypeNewListing, Title: "New property listed", Body: body, Link: link}, skip)
}
