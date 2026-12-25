package propertyrequests

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"rightproperty365.com/backend/internal/platform/httpx"
)

// Unanswered requests (API 0.76.0). A routed request is unanswered while its
// stage is NEW_ENQUIRY or ASSIGNED: nobody on the receiving side has replied
// or moved it on. The worker (SweepUnanswered) reminds the people who hold
// it once after REQUEST_REMINDER_HOURS, and tells the organisation's owners
// and managers once after REQUEST_ESCALATION_HOURS; the platform's
// administrators see every one of them in GET /v1/admin/unanswered-requests.

const (
	// EventUnanswered: the one reminder, to whoever holds the request.
	EventUnanswered = "PROPERTY_REQUEST_UNANSWERED"
	// EventEscalated: the one escalation, to the organisation's owners and
	// managers. Not written for a direct seller's request (nobody above them).
	EventEscalated = "PROPERTY_REQUEST_ESCALATED"

	// DefaultReminderHours and DefaultEscalationHours are the defaults of
	// REQUEST_REMINDER_HOURS and REQUEST_ESCALATION_HOURS.
	DefaultReminderHours   = 24
	DefaultEscalationHours = 72

	// UnansweredSweepInterval is how often the worker looks.
	UnansweredSweepInterval = 15 * time.Minute

	unansweredBatch = 200
)

// UnansweredEventTypes are the outbox events of this file.
func UnansweredEventTypes() []string { return []string{EventUnanswered, EventEscalated} }

// Unanswered reports whether nobody on the receiving side has answered r.
func (r StoredRequest) Unanswered() bool {
	return r.Status == StatusReceived && (r.Stage == StageNewEnquiry || r.Stage == StageAssigned)
}

// WaitingSince is when r reached whoever holds it now: when it was assigned,
// otherwise when it was sent.
func (r StoredRequest) WaitingSince() time.Time {
	if r.Stage == StageAssigned && r.StageChangedAt != nil {
		return *r.StageChangedAt
	}
	return r.CreatedAt
}

// UnansweredFilter selects one page of the unanswered requests.
type UnansweredFilter struct {
	// MarketIDs limits the list to these markets; nil means every market.
	MarketIDs []uuid.UUID
	// Before keeps the requests sent at or before it.
	Before time.Time
	Limit  int
	Offset int
}

const unansweredWhere = `pr.status = 'RECEIVED' AND pr.stage IN ('NEW_ENQUIRY', 'ASSIGNED')`

// ListUnanswered implements Store.
func (s *PostgresStore) ListUnanswered(ctx context.Context, f UnansweredFilter) ([]StoredRequest, int, error) {
	var markets []string
	if f.MarketIDs != nil {
		markets = uuidStrings(f.MarketIDs)
	}
	where := unansweredWhere + ` AND pr.created_at <= $2 AND ($1::text[] IS NULL OR pr.market_id IN (SELECT unnest($1::text[])::uuid))`
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*)`+requestFrom+`WHERE `+where, markets, f.Before).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count unanswered requests: %w", err)
	}
	limit := f.Limit
	if limit <= 0 {
		limit = MaxPageSize
	}
	items, err := collectRequests(s.pool.Query(ctx, `SELECT `+requestColumns+requestFrom+`WHERE `+where+`
		ORDER BY pr.created_at, pr.id LIMIT $3 OFFSET $4`, markets, f.Before, limit, max(f.Offset, 0)))
	if err != nil {
		return nil, 0, fmt.Errorf("list unanswered requests: %w", err)
	}
	return items, total, nil
}

// ListUnanswered implements Store.
func (s *MemoryStore) ListUnanswered(_ context.Context, f UnansweredFilter) ([]StoredRequest, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var kept []StoredRequest
	for _, req := range s.requests {
		r := s.stored(req)
		if !r.Unanswered() || r.CreatedAt.After(f.Before) || (f.MarketIDs != nil && !slices.Contains(f.MarketIDs, r.MarketID)) {
			continue
		}
		kept = append(kept, r)
	}
	newestFirst(kept)
	slices.Reverse(kept) // the longest-waiting first
	return pageOf(kept, f.Limit, f.Offset), len(kept), nil
}

// UnansweredResult is what one sweep did.
type UnansweredResult struct{ Reminded, Escalated int }

// SweepUnanswered sends, once per request, the reminder for the requests
// that have waited remindAfter with whoever holds them, and the escalation
// for those sent escalateAfter ago (0 switches either off). At most
// unansweredBatch of each per run; the rest follow on the next run.
func (s *PostgresStore) SweepUnanswered(ctx context.Context, now time.Time, remindAfter, escalateAfter time.Duration) (UnansweredResult, error) {
	var out UnansweredResult
	mark := func(column, since, event string, cutoff time.Time, organisationsOnly bool) (int, error) {
		tx, err := s.pool.Begin(ctx)
		if err != nil {
			return 0, err
		}
		defer func() { _ = tx.Rollback(ctx) }()
		rows, err := tx.Query(ctx, `
			UPDATE property_requests pr SET `+column+` = $1
			WHERE pr.id IN (SELECT pr.id FROM property_requests pr WHERE `+unansweredWhere+` AND pr.`+column+` IS NULL AND `+since+` <= $2
			                ORDER BY pr.created_at LIMIT $3 FOR UPDATE SKIP LOCKED)
			RETURNING pr.id, pr.reference, pr.listing_id, pr.market_id, pr.recipient_user_id, pr.recipient_organisation_id, pr.created_at`,
			now, cutoff, unansweredBatch)
		if err != nil {
			return 0, fmt.Errorf("mark unanswered requests: %w", err)
		}
		type hit struct {
			id, listing, market uuid.UUID
			reference           string
			user, org           *uuid.UUID
			created             time.Time
		}
		hits, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (hit, error) {
			var h hit
			err := row.Scan(&h.id, &h.reference, &h.listing, &h.market, &h.user, &h.org, &h.created)
			return h, err
		})
		if err != nil {
			return 0, fmt.Errorf("mark unanswered requests: %w", err)
		}
		sent := 0
		for _, h := range hits {
			if organisationsOnly && h.org == nil {
				continue
			}
			if err := insertOutbox(ctx, tx, event, h.id, map[string]any{
				"request_id": h.id, "reference": h.reference, "listing_id": h.listing, "market_id": h.market,
				"recipient_user_id": h.user, "organisation_id": h.org, "sent_at": h.created, "occurred_at": now,
			}, now); err != nil {
				return 0, err
			}
			sent++
		}
		return sent, tx.Commit(ctx)
	}
	var err error
	if remindAfter > 0 {
		if out.Reminded, err = mark("unanswered_reminded_at", "COALESCE(CASE WHEN pr.stage = 'ASSIGNED' THEN pr.stage_changed_at END, pr.created_at)",
			EventUnanswered, now.Add(-remindAfter), false); err != nil {
			return out, err
		}
	}
	if escalateAfter > 0 {
		if out.Escalated, err = mark("unanswered_escalated_at", "pr.created_at", EventEscalated, now.Add(-escalateAfter), true); err != nil {
			return out, err
		}
	}
	return out, nil
}

// Unanswered returns one page of the unanswered requests for an administrator.
func (s *Service) Unanswered(ctx context.Context, f UnansweredFilter) ([]StoredRequest, int, error) {
	items, total, err := s.store.ListUnanswered(ctx, f)
	if err != nil {
		return nil, 0, fmt.Errorf("list unanswered requests: %w", err)
	}
	return items, total, nil
}

// unansweredView is one row of the administrators' queue. It carries no
// contact details and no message: the reference, the listing, who holds it
// and how long it has waited.
type unansweredView struct {
	RequestID      uuid.UUID     `json:"request_id"`
	Reference      string        `json:"reference"`
	ListingID      uuid.UUID     `json:"listing_id"`
	Listing        *InboxListing `json:"listing"`
	RequestType    string        `json:"request_type"`
	Stage          string        `json:"stage"`
	StageLabel     string        `json:"stage_label"`
	RecipientType  string        `json:"recipient_type"`
	OrganisationID *uuid.UUID    `json:"organisation_id"`
	AssigneeUserID *uuid.UUID    `json:"assignee_user_id"`
	AssigneeName   *string       `json:"assignee_name"`
	CreatedAt      time.Time     `json:"created_at"`
	WaitingSince   time.Time     `json:"waiting_since"`
	WaitingHours   int           `json:"waiting_hours"`
	RemindedAt     *time.Time    `json:"reminded_at"`
	EscalatedAt    *time.Time    `json:"escalated_at"`
}

// MaxUnansweredHours is the largest min_hours the queue accepts (30 days).
const MaxUnansweredHours = 720

// Unanswered serves GET /v1/admin/unanswered-requests: the routed requests
// nobody has answered for min_hours (default 24), the longest-waiting first.
func (h *Handler) Unanswered(w http.ResponseWriter, r *http.Request) {
	_, markets, ok := h.admin(w, r)
	if !ok {
		return
	}
	fields := map[string]string{}
	page, size := paging(r, fields)
	hours := DefaultReminderHours
	if raw := r.URL.Query().Get("min_hours"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 || n > MaxUnansweredHours {
			fields["min_hours"] = "must be a whole number from 0 to " + strconv.Itoa(MaxUnansweredHours)
		} else {
			hours = n
		}
	}
	if len(fields) > 0 {
		h.fail(w, r, &ValidationError{Fields: fields})
		return
	}
	now := h.svc.now().UTC()
	stored, total, err := h.svc.Unanswered(r.Context(), UnansweredFilter{MarketIDs: markets, Before: now.Add(-time.Duration(hours) * time.Hour),
		Limit: size, Offset: (page - 1) * size})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	names, err := h.listingNames(r.Context(), listingIDs(stored))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	items := make([]unansweredView, 0, len(stored))
	for _, s := range stored {
		v := unansweredView{RequestID: s.ID, Reference: s.Reference, ListingID: s.ListingID, Listing: listingOf(names, s.ListingID),
			RequestType: s.RequestType, Stage: s.Stage, StageLabel: StageLabel(s.Stage), CreatedAt: s.CreatedAt, WaitingSince: s.WaitingSince(),
			WaitingHours: int(now.Sub(s.CreatedAt).Hours()), RemindedAt: s.UnansweredRemindedAt, EscalatedAt: s.UnansweredEscalatedAt}
		if s.Recipient != nil {
			v.RecipientType, v.OrganisationID = s.Recipient.Type, s.Recipient.OrganisationID
			if s.Recipient.UserID != nil {
				v.AssigneeUserID = s.Recipient.UserID
				if h.svc.assignees != nil {
					name, err := h.svc.assignees.Name(r.Context(), *s.Recipient.UserID)
					if err != nil {
						h.fail(w, r, err)
						return
					}
					v.AssigneeName = optional(name)
				}
			}
		}
		items = append(items, v)
	}
	w.Header().Set("Cache-Control", "private, no-store")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"items": items, "page": page, "page_size": size, "total": total, "total_pages": totalPages(total, size), "min_hours": hours,
	})
}
