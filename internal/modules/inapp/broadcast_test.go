package inapp

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// Announcements and new-listing notices, on both stores: who gets them, that
// a second run adds nothing, the preferences, and what an administrator may
// write.
func TestBroadcastRules(t *testing.T) {
	broadcastRules(t, NewMemoryStore(), uuid.New(), uuid.New(), uuid.New())
}

func TestBroadcastRulesPostgres(t *testing.T) {
	pool := openTestDatabase(t)
	ctx := context.Background()
	ids := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
	for _, u := range ids {
		if _, err := pool.Exec(ctx, `INSERT INTO users (id, email, full_name, status, email_verified_at) VALUES ($1, $2, 'Broadcast Tester', 'ACTIVE', now())`,
			u, "broadcast."+u.String()[:8]+"@example.test"); err != nil {
			t.Fatal(err)
		}
	}
	// Devices other tests left behind would also be recipients: this test
	// counts its own three people only (see mine below).
	broadcastRules(t, NewPostgresStore(pool), ids[0], ids[1], ids[2])
}

func broadcastRules(t *testing.T, store Store, alice, bob, carol uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	svc := NewService(store, "fake", slog.New(slog.NewTextHandler(io.Discard, nil)), func() time.Time { return now })

	// Alice has the app with push on, Bob has it with push off, Carol does not have it.
	for _, d := range []struct {
		user    uuid.UUID
		consent bool
	}{{alice, true}, {bob, false}} {
		if _, _, err := store.UpsertDevice(ctx, Device{UserID: d.user, Token: "tok-" + uuid.NewString(), Platform: PlatformAndroid,
			AppVersion: "1.0", PushConsent: d.consent, LastSeenAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	users, err := store.DeviceUserIDs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	has := func(u uuid.UUID) bool {
		for _, x := range users {
			if x == u {
				return true
			}
		}
		return false
	}
	if !has(alice) || !has(bob) || has(carol) {
		t.Fatalf("app users: alice %v bob %v carol %v", has(alice), has(bob), has(carol))
	}
	inbox := func(u uuid.UUID, typ string) []Notification {
		t.Helper()
		items, _, err := store.List(ctx, u, false, 0, 50)
		if err != nil {
			t.Fatal(err)
		}
		var out []Notification
		for _, n := range items {
			if n.Type == typ {
				out = append(out, n)
			}
		}
		return out
	}

	// What an administrator may write.
	admin := uuid.Nil
	if _, ok := store.(*PostgresStore); ok {
		admin = alice // created_by is a users row
	} else {
		admin = uuid.New()
	}
	var verr *ValidationError
	_, err = svc.Announce(ctx, admin, "Ada Admin", BroadcastInput{Title: " ", Body: strings.Repeat("x", MaxBodyRunes+1), Link: "https://example.test"})
	if !errors.As(err, &verr) || verr.Fields["title"] == "" || verr.Fields["body"] == "" || verr.Fields["link"] == "" {
		t.Fatalf("validation: %v", err)
	}
	if _, err := svc.Announce(ctx, admin, "Ada Admin", BroadcastInput{Title: "Two\nlines", Body: "ok"}); !errors.As(err, &verr) || verr.Fields["title"] == "" {
		t.Fatalf("a title of two lines: %v", err)
	}

	b, err := svc.Announce(ctx, admin, "Ada Admin", BroadcastInput{Title: "  Open day on Saturday ", Body: "Meet the agents in Harare.", Link: ""})
	if err != nil || b.Status != BroadcastQueued || b.Title != "Open day on Saturday" || b.Link != DefaultBroadcastLink {
		t.Fatalf("announce: %+v %v", b, err)
	}
	if n := len(inbox(alice, TypeAnnouncement)); n != 0 {
		t.Fatalf("nothing is sent before the worker runs: %d", n)
	}
	if _, err := svc.ProcessBroadcasts(ctx); err != nil {
		t.Fatal(err)
	}
	// Again: nothing queued, and nobody gets it twice.
	if done, err := svc.ProcessBroadcasts(ctx); err != nil || done != 0 {
		t.Fatalf("second run: %d %v", done, err)
	}
	got := inbox(alice, TypeAnnouncement)
	if len(got) != 1 || got[0].Title != "Open day on Saturday" || got[0].Body != "Meet the agents in Harare." || got[0].Link != DefaultBroadcastLink ||
		got[0].SourceEventID != b.ID {
		t.Fatalf("alice's inbox: %+v", got)
	}
	if len(inbox(bob, TypeAnnouncement)) != 1 || len(inbox(carol, TypeAnnouncement)) != 0 {
		t.Fatalf("bob %d carol %d", len(inbox(bob, TypeAnnouncement)), len(inbox(carol, TypeAnnouncement)))
	}
	page, err := svc.Broadcasts(ctx, 1)
	if err != nil || page.Total < 1 {
		t.Fatalf("list: %+v %v", page, err)
	}
	var sent Broadcast
	for _, x := range page.Items {
		if x.ID == b.ID {
			sent = x
		}
	}
	if sent.Status != BroadcastSent || sent.SentAt == nil || sent.Recipients < 2 || sent.CreatedByName != "Ada Admin" {
		t.Fatalf("the record: %+v", sent)
	}

	// Push: queued for Alice's device (consent), not for Bob's.
	jobs, err := store.ClaimPush(ctx, now, 500, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	pushed := map[uuid.UUID]int{}
	for _, j := range jobs {
		if j.Notification.SourceEventID == b.ID {
			pushed[j.Notification.UserID]++
		}
	}
	if pushed[alice] != 1 || pushed[bob] != 0 {
		t.Fatalf("pushes: %v", pushed)
	}

	// A new listing: everybody on the app except the one to skip. Alice
	// switched the type's push off: she still has the inbox item, no push.
	off := false
	if err := store.SetPreferences(ctx, alice, []PreferenceChange{{Type: TypeNewListing, Push: &off}}, SourceApp, now); err != nil {
		t.Fatal(err)
	}
	event := uuid.New()
	if _, err := svc.NotifyNewListing(ctx, event, bob, "Three-bedroom house", "Borrowdale", "/listings/three-bedroom-house"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.NotifyNewListing(ctx, event, bob, "Three-bedroom house", "Borrowdale", "/listings/three-bedroom-house"); err != nil {
		t.Fatal(err)
	}
	listed := inbox(alice, TypeNewListing)
	if len(listed) != 1 || listed[0].Title != "New property listed" || listed[0].Body != "Three-bedroom house, Borrowdale" ||
		listed[0].Link != "/listings/three-bedroom-house" {
		t.Fatalf("alice's new listing: %+v", listed)
	}
	if len(inbox(bob, TypeNewListing)) != 0 {
		t.Fatal("the skipped person got the notice")
	}
	jobs, err = store.ClaimPush(ctx, now.Add(time.Hour), 500, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range jobs {
		if j.Notification.SourceEventID == event {
			t.Fatalf("a push for a type switched off: %+v", j.Notification)
		}
	}
	// Both types are in the catalogue, and neither is essential.
	for _, typ := range []string{TypeNewListing, TypeAnnouncement} {
		if info, ok := Lookup(typ); !ok || info.Essential || info.Label == "" {
			t.Fatalf("%s: %+v %v", typ, info, ok)
		}
	}
}
