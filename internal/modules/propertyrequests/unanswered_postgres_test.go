package propertyrequests

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
)

// The reminder goes once to a request that has waited with whoever holds
// it; the escalation once, for an organisation's request only; an answered
// request gets neither. Uses the throwaway database.
func TestPostgresUnansweredSweep(t *testing.T) {
	pool := openFunnelDatabase(t)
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
	org, seller, agent, orgListing, sellerListing := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	exec(`INSERT INTO organisations (id, market_id, name, kind, status) VALUES ($1, $2, $3, 'AGENCY', 'ACTIVE')`, org, market, "Unanswered "+org.String()[:8])
	for _, u := range []uuid.UUID{seller, agent} {
		exec(`INSERT INTO users (id, email, full_name, status, email_verified_at) VALUES ($1, $2, 'Unanswered Tester', 'ACTIVE', now())`,
			u, "unanswered."+u.String()[:8]+"@example.test")
	}
	exec(`INSERT INTO listings (id, market_id, title, status, price_amount, currency_code, organisation_id) VALUES ($1, $2, 'Unanswered', 'PUBLISHED', 100, 'USD', $3)`,
		orgListing, market, org)
	exec(`INSERT INTO listings (id, market_id, title, status, price_amount, currency_code, seller_user_id) VALUES ($1, $2, 'Unanswered', 'PUBLISHED', 100, 'USD', $3)`,
		sellerListing, market, seller)
	// Everything left by other tests is out of the way: this test owns the sweep's view.
	exec(`UPDATE property_requests SET unanswered_reminded_at = now(), unanswered_escalated_at = now()
		WHERE unanswered_reminded_at IS NULL OR unanswered_escalated_at IS NULL`)

	now := time.Now().UTC().Truncate(time.Microsecond)
	request := func(listing uuid.UUID, kind string, user, organisation *uuid.UUID, stage string, age time.Duration, stageChanged *time.Time) uuid.UUID {
		t.Helper()
		id := uuid.New()
		exec(`INSERT INTO property_requests (id, reference, market_id, listing_id, request_type, status, message, preferred_contact_method,
				idempotency_key, request_hash, guest_name, guest_email, consent_privacy_version, consent_accepted_at, recipient_type,
				recipient_user_id, recipient_organisation_id, stage, stage_changed_at, created_at, updated_at)
			VALUES ($1, $2, $3, $4, 'ENQUIRY', 'RECEIVED', 'Hello', 'EMAIL', $2, 'hash', 'Guest', 'guest@example.test', '2026-01', $5, $6, $7, $8, $9, $10, $5, $5)`,
			id, "RP-UA"+id.String()[:8], market, listing, now.Add(-age), kind, user, organisation, stage, stageChanged)
		return id
	}
	inbox := request(orgListing, RecipientOrganisation, nil, &org, StageNewEnquiry, 30*time.Hour, nil)
	old := request(orgListing, RecipientOrganisation, nil, &org, StageNewEnquiry, 80*time.Hour, nil)
	direct := request(sellerListing, RecipientSeller, &seller, nil, StageNewEnquiry, 80*time.Hour, nil)
	fresh := request(orgListing, RecipientOrganisation, nil, &org, StageNewEnquiry, 2*time.Hour, nil)
	justAssigned := now.Add(-time.Hour)
	reassigned := request(orgListing, RecipientAgent, &agent, &org, StageAssigned, 30*time.Hour, &justAssigned)
	answered := request(orgListing, RecipientOrganisation, nil, &org, StageContacted, 80*time.Hour, &justAssigned)
	all := []uuid.UUID{inbox, old, direct, fresh, reassigned, answered}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM outbox_events WHERE aggregate_id = ANY($1)`, all)
		_, _ = pool.Exec(ctx, `DELETE FROM property_requests WHERE id = ANY($1)`, all)
	})
	events := func(id uuid.UUID) []string {
		t.Helper()
		rows, err := pool.Query(ctx, `SELECT event_type FROM outbox_events WHERE aggregate_id = $1 ORDER BY event_type`, id)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var e string
			if err := rows.Scan(&e); err != nil {
				t.Fatal(err)
			}
			out = append(out, e)
		}
		return out
	}

	s := NewPostgresStore(pool)
	// Switched off: nothing.
	if r, err := s.SweepUnanswered(ctx, now, 0, 0); err != nil || r.Reminded+r.Escalated != 0 {
		t.Fatalf("off: %+v %v", r, err)
	}
	r, err := s.SweepUnanswered(ctx, now, 24*time.Hour, 72*time.Hour)
	if err != nil || r.Reminded != 3 || r.Escalated != 1 {
		t.Fatalf("first sweep: %+v %v", r, err)
	}
	for id, want := range map[uuid.UUID][]string{
		inbox:      {EventUnanswered},
		old:        {EventEscalated, EventUnanswered},
		direct:     {EventUnanswered}, // marked escalated, but there is nobody above a direct seller
		fresh:      nil,
		reassigned: nil, // it reached its new holder an hour ago
		answered:   nil,
	} {
		got := events(id)
		if len(got) != len(want) {
			t.Fatalf("events of %s: %v, want %v", id, got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("events of %s: %v, want %v", id, got, want)
			}
		}
	}
	// Once only.
	if r, err := s.SweepUnanswered(ctx, now.Add(time.Minute), 24*time.Hour, 72*time.Hour); err != nil || r.Reminded+r.Escalated != 0 {
		t.Fatalf("second sweep: %+v %v", r, err)
	}

	// The queue: the longest-waiting first, with the marks, limited by market and age.
	items, total, err := s.ListUnanswered(ctx, UnansweredFilter{MarketIDs: []uuid.UUID{market}, Before: now.Add(-24 * time.Hour), Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	mine := map[uuid.UUID]StoredRequest{}
	for _, item := range items {
		mine[item.ID] = item
	}
	if _, ok := mine[fresh]; ok || total < 4 {
		t.Fatalf("queue: fresh listed %v, total %d", ok, total)
	}
	if _, ok := mine[answered]; ok {
		t.Fatal("an answered request is in the queue")
	}
	if got := mine[old]; got.UnansweredRemindedAt == nil || got.UnansweredEscalatedAt == nil || !got.Unanswered() {
		t.Fatalf("the escalated request: %+v", got)
	}
	if got := mine[reassigned]; got.UnansweredRemindedAt != nil || !got.WaitingSince().Equal(justAssigned) {
		t.Fatalf("the reassigned request: reminded %v, waiting since %v", got.UnansweredRemindedAt, got.WaitingSince())
	}
	if _, total, err := s.ListUnanswered(ctx, UnansweredFilter{MarketIDs: []uuid.UUID{}, Before: now, Limit: 10}); err != nil || total != 0 {
		t.Fatalf("no market: %d %v", total, err)
	}
}
