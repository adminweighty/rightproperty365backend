package appointments

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

// A proposed appointment is stored with its entry and the event that tells
// the customer; a request takes one appointment only. Uses the throwaway
// database.
func TestPostgresCreateProposed(t *testing.T) {
	pool := openTestDatabase(t)
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	var market uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT id FROM markets WHERE code = 'ZW'`).Scan(&market); err != nil {
		t.Fatal(err)
	}
	seller, customer, listing, request := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	for _, u := range []uuid.UUID{seller, customer} {
		exec(`INSERT INTO users (id, email, full_name, status, email_verified_at) VALUES ($1, $2, 'Proposal Tester', 'ACTIVE', now())`,
			u, "proposal."+u.String()[:8]+"@example.test")
	}
	exec(`INSERT INTO listings (id, market_id, title, status, price_amount, currency_code, seller_user_id) VALUES ($1, $2, 'Proposal', 'PUBLISHED', 100, 'USD', $3)`,
		listing, market, seller)
	now := time.Now().UTC().Truncate(time.Microsecond)
	exec(`INSERT INTO property_requests (id, reference, market_id, listing_id, request_type, status, message, preferred_contact_method,
			idempotency_key, request_hash, customer_user_id, consent_privacy_version, consent_accepted_at, recipient_type,
			recipient_user_id, stage, created_at, updated_at)
		VALUES ($1, $2, $3, $4, 'ENQUIRY', 'RECEIVED', 'Hello', 'EMAIL', $2, 'hash', $5, '2026-01', $6, 'SELLER', $7, 'NEW_ENQUIRY', $6, $6)`,
		request, "RP-PV"+request.String()[:8], market, listing, customer, now, seller)

	s := NewPostgresStore(pool)
	start := now.Add(48 * time.Hour).Truncate(time.Second)
	build := func() (Appointment, TimelineEntry) {
		id := uuid.New()
		a := Appointment{ID: id, Reference: "APT-PV" + id.String()[:8], Type: TypeViewing, Status: StatusRescheduleRequested, MarketID: market,
			Timezone: "Africa/Harare", ListingID: &listing, PropertyRequestID: &request, LinkedReference: "RP-PV",
			CustomerUserID: &customer, CustomerName: "Proposal Tester", CustomerEmail: "proposal@example.test", PreferredContactMethod: "EMAIL",
			RecipientType: RecipientSeller, AssignedUserID: &seller, StartUTC: start, DurationMinutes: DefaultDurationMinutes,
			ProposedStartUTC: &start, ProposedBy: PartyProfessional, CreatedAt: now, UpdatedAt: now}
		return a, TimelineEntry{ID: uuid.New(), AppointmentID: id, Event: TimelineRescheduleRequested, ActorType: PartyProfessional,
			ActorUserID: &seller, ToStatus: StatusRescheduleRequested, StartUTC: &start, At: now}
	}
	var made []uuid.UUID
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM outbox_events WHERE aggregate_id = ANY($1)`, made)
		_, _ = pool.Exec(ctx, `DELETE FROM appointment_timeline WHERE appointment_id = ANY($1)`, made)
		_, _ = pool.Exec(ctx, `DELETE FROM appointments WHERE property_request_id = $1`, request)
		_, _ = pool.Exec(ctx, `DELETE FROM property_requests WHERE id = $1`, request)
	})

	if _, err := s.ForRequest(ctx, request); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no appointment yet: %v", err)
	}
	a, entry := build()
	made = append(made, a.ID)
	if _, err := s.CreateProposed(ctx, a, entry); err != nil {
		t.Fatal(err)
	}
	got, err := s.ForRequest(ctx, request)
	if err != nil || got.ID != a.ID || got.Status != StatusRescheduleRequested || got.ProposedBy != PartyProfessional ||
		got.ProposedStartUTC == nil || !got.ProposedStartUTC.Equal(start) {
		t.Fatalf("stored: %+v %v", got, err)
	}
	var events, entries int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM outbox_events WHERE aggregate_id = $1 AND event_type = $2`, a.ID, EventRescheduleRequested).Scan(&events); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM appointment_timeline WHERE appointment_id = $1`, a.ID).Scan(&entries); err != nil {
		t.Fatal(err)
	}
	if events != 1 || entries != 1 {
		t.Fatalf("events %d, entries %d", events, entries)
	}
	// A second appointment for the same request is refused and leaves nothing behind.
	b, entryB := build()
	made = append(made, b.ID)
	if _, err := s.CreateProposed(ctx, b, entryB); !errors.Is(err, ErrRequestHasAppointment) {
		t.Fatalf("second proposal: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM outbox_events WHERE aggregate_id = $1`, b.ID).Scan(&events); err != nil || events != 0 {
		t.Fatalf("a refused proposal wrote %d events (%v)", events, err)
	}
}
