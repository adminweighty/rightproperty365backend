package subscriptions

// Pricing packages (API 0.63.0). The subscription plan is the one thing
// administrators edit and professionals buy: its price, its benefits and its
// MAX_ACTIVE_LISTINGS limit, which the listing-package engine enforces by
// mirroring the plan (PlanMirror). Beside each price a plan may carry a
// founding price: the first subscribers (FoundingOffer.Places of them) are
// invoiced at it and keep it for FoundingOffer.LockMonths.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"rightproperty365.com/backend/internal/platform/auth"
	"rightproperty365.com/backend/internal/platform/httpx"
)

// FallbackCurrency is the currency a subscription is invoiced in when the
// plan has no price in the market's own: one price can serve every country.
const FallbackCurrency = "USD"

// Limits of the founding offer.
const (
	MaxFoundingPlaces = 100000
	MaxFoundingMonths = 120
)

// FoundingOffer says whether founding prices are offered, to how many
// subscribers, and for how long a subscriber keeps the founding price.
type FoundingOffer struct {
	Enabled    bool `json:"enabled"`
	Places     int  `json:"places"`
	LockMonths int  `json:"lock_months"`
}

// DefaultFoundingOffer is the offer of a database that has none stored.
func DefaultFoundingOffer() FoundingOffer { return FoundingOffer{Places: 100, LockMonths: 12} }

// FoundingStatus is the offer as it stands for one subscriber.
type FoundingStatus struct {
	Offer FoundingOffer
	// Taken counts the places used: the members, and the subscribers with a
	// founding invoice still waiting for payment.
	Taken int
	// Member: the subscriber holds a place, until LockedUntil.
	Member      bool
	LockedUntil time.Time
}

// PlacesLeft is how many founding places are still free.
func (s FoundingStatus) PlacesLeft() int {
	if !s.Offer.Enabled {
		return 0
	}
	return max(s.Offer.Places-s.Taken, 0)
}

// Applies reports whether the subscriber is invoiced the founding price at
// now: a member while their lock runs, or anybody while places remain.
func (s FoundingStatus) Applies(now time.Time) bool {
	if s.Member {
		return now.Before(s.LockedUntil)
	}
	return s.PlacesLeft() > 0
}

// PlanMirror is a plan as the listing-package engine needs it: the package
// that enforces the plan's listing limit is written from it.
type PlanMirror struct {
	PlanID      uuid.UUID
	Code        string
	Name        string
	Description string
	// Limit nil is unlimited.
	Limit  *int
	Active bool
	Sort   int
}

// MirrorOf returns the mirror of a plan; false for a plan that sets no
// listing limit (it grants no package).
func MirrorOf(p Plan) (PlanMirror, bool) {
	limit, ok := p.Limit(FeatureMaxActiveListings)
	if !ok || p.PackageCode == "" {
		return PlanMirror{}, false
	}
	description := p.Description
	if len([]rune(description)) > 1000 {
		description = string([]rune(description)[:1000])
	}
	name := p.Name
	if len([]rune(name)) > 80 {
		name = string([]rune(name)[:80])
	}
	return PlanMirror{PlanID: p.ID, Code: p.PackageCode, Name: name, Description: description, Limit: limit, Active: p.Status == PlanActive, Sort: min(max(p.SortOrder, 0), 10000)}, true
}

var notCode = regexp.MustCompile(`[^A-Z0-9]+`)

// packageCodeFor derives a listing package code from a plan's name
// ("Agency 10" is AGENCY_10); a name that gives none uses the plan's id.
func packageCodeFor(p Plan) string {
	code := strings.Trim(notCode.ReplaceAllString(strings.ToUpper(p.Name), "_"), "_")
	if len(code) > 32 {
		code = strings.Trim(code[:32], "_")
	}
	if !packageCodeRe.MatchString(code) {
		code = "PLAN_" + strings.ToUpper(strings.ReplaceAll(p.ID.String(), "-", "")[:12])
	}
	return code
}

// ---------------------------------------------------------------------------
// Service
// ---------------------------------------------------------------------------

// charge is what a subscriber is invoiced for a plan and period.
type charge struct {
	Amount   string
	Currency string
	Founding bool
}

// chargeFor returns the price of plan for period in currency, falling back
// to FallbackCurrency when the plan has none in it, and the founding price
// when the plan has one and it applies to the subscriber now.
func (s *Service) chargeFor(ctx context.Context, plan Plan, currency, period, kind string, subscriberID uuid.UUID, now time.Time) (charge, error) {
	price, ok := plan.PriceFor(currency, period)
	if !ok {
		if price, ok = plan.PriceFor(FallbackCurrency, period); !ok {
			return charge{}, ErrPriceMissing
		}
		currency = FallbackCurrency
	}
	out := charge{Amount: price.Amount, Currency: currency}
	if price.FoundingAmount == "" {
		return out, nil
	}
	st, err := s.d.Store.Founding(ctx, kind, subscriberID)
	if err != nil {
		return charge{}, err
	}
	if st.Applies(now) {
		out.Amount, out.Founding = price.FoundingAmount, true
	}
	return out, nil
}

// foundingLock is until when a subscriber who takes a place now keeps it.
func foundingLock(offer FoundingOffer, now time.Time) time.Time {
	months := offer.LockMonths
	if months <= 0 {
		months = DefaultFoundingOffer().LockMonths
	}
	return now.AddDate(0, months, 0)
}

// FoundingView is the founding offer as shown: its settings and what is left.
type FoundingView struct {
	Enabled    bool `json:"enabled"`
	Places     int  `json:"places"`
	PlacesLeft int  `json:"places_left"`
	Taken      int  `json:"taken"`
	LockMonths int  `json:"lock_months"`
}

func foundingView(st FoundingStatus) FoundingView {
	return FoundingView{Enabled: st.Offer.Enabled, Places: st.Offer.Places, PlacesLeft: st.PlacesLeft(), Taken: st.Taken, LockMonths: st.Offer.LockMonths}
}

// Founding returns the founding offer and how many places are left.
func (s *Service) Founding(ctx context.Context) (FoundingView, error) {
	st, err := s.d.Store.Founding(ctx, "", uuid.Nil)
	if err != nil {
		return FoundingView{}, err
	}
	return foundingView(st), nil
}

// FoundingInput is the body of PUT /v1/admin/founding-offer.
type FoundingInput struct {
	Enabled    *bool `json:"enabled"`
	Places     *int  `json:"places"`
	LockMonths *int  `json:"lock_months"`
}

// SetFounding changes the founding offer. Members keep the lock they were
// given; a new lock length applies to places taken from now on.
func (s *Service) SetFounding(ctx context.Context, p *auth.Principal, in FoundingInput) (FoundingView, error) {
	cur, err := s.d.Store.Founding(ctx, "", uuid.Nil)
	if err != nil {
		return FoundingView{}, err
	}
	offer, fields := cur.Offer, map[string]string{}
	if in.Enabled != nil {
		offer.Enabled = *in.Enabled
	}
	if in.Places != nil {
		if *in.Places < 0 || *in.Places > MaxFoundingPlaces {
			fields["places"] = fmt.Sprintf("must be between 0 and %d", MaxFoundingPlaces)
		}
		offer.Places = *in.Places
	}
	if in.LockMonths != nil {
		if *in.LockMonths < 1 || *in.LockMonths > MaxFoundingMonths {
			fields["lock_months"] = fmt.Sprintf("must be between 1 and %d", MaxFoundingMonths)
		}
		offer.LockMonths = *in.LockMonths
	}
	if len(fields) > 0 {
		return FoundingView{}, &ValidationError{Fields: fields}
	}
	var by *uuid.UUID
	if p != nil {
		id := p.UserID
		by = &id
	}
	if err := s.d.Store.SetFoundingOffer(ctx, offer, by, s.now()); err != nil {
		return FoundingView{}, err
	}
	return s.Founding(ctx)
}

// ---------------------------------------------------------------------------
// HTTP
// ---------------------------------------------------------------------------

// Pricing handles GET /v1/pricing: the pricing packages on offer and the
// founding offer. Public: the same for everyone.
func (h *Handler) Pricing(w http.ResponseWriter, r *http.Request) {
	plans, err := h.svc.Plans(r.Context(), false)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	founding, err := h.svc.Founding(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	out := struct {
		Packages []PlanView   `json:"packages"`
		Founding FoundingView `json:"founding"`
		Note     string       `json:"payment_note"`
	}{Packages: []PlanView{}, Founding: founding, Note: PaymentInstructions}
	now := h.now()
	for _, plan := range plans {
		// A plan whose offer has ended is no longer shown.
		if plan.OfferOpen(now) {
			out.Packages = append(out.Packages, PlanViewOf(plan))
		}
	}
	w.Header().Set("Cache-Control", "public, max-age=60")
	httpx.WriteJSON(w, http.StatusOK, out)
}

// AdminFounding handles GET /v1/admin/founding-offer.
func (h *Handler) AdminFounding(w http.ResponseWriter, r *http.Request) {
	v, err := h.svc.Founding(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	private(w)
	httpx.WriteJSON(w, http.StatusOK, v)
}

// SetAdminFounding handles PUT /v1/admin/founding-offer.
func (h *Handler) SetAdminFounding(w http.ResponseWriter, r *http.Request) {
	p := principal(w, r)
	if p == nil {
		return
	}
	var in FoundingInput
	if !httpx.DecodeJSON(w, r, &in) {
		return
	}
	v, err := h.svc.SetFounding(r.Context(), p, in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	private(w)
	httpx.WriteJSON(w, http.StatusOK, v)
}

// ---------------------------------------------------------------------------
// Postgres
// ---------------------------------------------------------------------------

// PlanMirrorTxFunc writes a plan's mirror inside the plan's transaction.
type PlanMirrorTxFunc func(ctx context.Context, tx pgx.Tx, m PlanMirror, at time.Time) error

// SetPlanMirror sets the hook that keeps the listing packages mirroring a
// plan in step with it (wiring).
func (s *PostgresStore) SetPlanMirror(fn PlanMirrorTxFunc) { s.mirror = fn }

// mirrorPlan calls the hook for a plan that has a mirror.
func (s *PostgresStore) mirrorPlan(ctx context.Context, tx pgx.Tx, p Plan) error {
	if s.mirror == nil {
		return nil
	}
	m, ok := MirrorOf(p)
	if !ok {
		return nil
	}
	return s.mirror(ctx, tx, m, p.UpdatedAt)
}

func readFoundingOffer(ctx context.Context, q querier) (FoundingOffer, error) {
	o := DefaultFoundingOffer()
	err := q.QueryRow(ctx, `SELECT enabled, places, lock_months FROM founding_offer WHERE id`).Scan(&o.Enabled, &o.Places, &o.LockMonths)
	if errors.Is(err, pgx.ErrNoRows) {
		return DefaultFoundingOffer(), nil
	}
	if err != nil {
		return FoundingOffer{}, fmt.Errorf("read founding offer: %w", err)
	}
	return o, nil
}

// SetFoundingOffer implements Store.
func (s *PostgresStore) SetFoundingOffer(ctx context.Context, o FoundingOffer, by *uuid.UUID, at time.Time) error {
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO founding_offer (id, enabled, places, lock_months, updated_by, updated_at) VALUES (true, $1, $2, $3, $4, $5)
		ON CONFLICT (id) DO UPDATE SET enabled = $1, places = $2, lock_months = $3, updated_by = $4, updated_at = $5`,
		o.Enabled, o.Places, o.LockMonths, by, at); err != nil {
		return fmt.Errorf("save founding offer: %w", err)
	}
	return nil
}

// Founding implements Store.
func (s *PostgresStore) Founding(ctx context.Context, kind string, subscriberID uuid.UUID) (FoundingStatus, error) {
	offer, err := readFoundingOffer(ctx, s.pool)
	if err != nil {
		return FoundingStatus{}, err
	}
	st := FoundingStatus{Offer: offer}
	if err := s.pool.QueryRow(ctx, `
		SELECT (SELECT count(*) FROM founding_members)
		     + (SELECT count(*) FROM (SELECT DISTINCT x.subscriber_kind, x.subscriber_id FROM subscriptions x
		          WHERE x.status = 'PENDING_PAYMENT' AND x.founding AND NOT EXISTS (
		            SELECT 1 FROM founding_members m WHERE m.subscriber_kind = x.subscriber_kind AND m.subscriber_id = x.subscriber_id)) waiting)`).Scan(&st.Taken); err != nil {
		return FoundingStatus{}, fmt.Errorf("count founding places: %w", err)
	}
	if subscriberID == uuid.Nil {
		return st, nil
	}
	err = s.pool.QueryRow(ctx, `SELECT locked_until FROM founding_members WHERE subscriber_kind = $1 AND subscriber_id = $2`, kind, subscriberID).Scan(&st.LockedUntil)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return FoundingStatus{}, fmt.Errorf("read founding member: %w", err)
	default:
		st.Member, st.LockedUntil = true, st.LockedUntil.UTC()
	}
	return st, nil
}

// claimFounding gives the subscriber of x a founding place until until,
// unless they hold one already.
func claimFounding(ctx context.Context, tx pgx.Tx, x Subscription, until time.Time) error {
	if _, err := tx.Exec(ctx, `
		INSERT INTO founding_members (subscriber_kind, subscriber_id, subscription_id, claimed_at, locked_until) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (subscriber_kind, subscriber_id) DO NOTHING`, x.SubscriberKind, x.SubscriberID, x.ID, x.UpdatedAt, until); err != nil {
		return fmt.Errorf("claim founding place: %w", err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Memory
// ---------------------------------------------------------------------------

// PlanMirrorFunc writes a plan's mirror in memory.
type PlanMirrorFunc func(m PlanMirror, at time.Time)

// SetPlanMirror sets the hook that keeps the listing packages mirroring a
// plan in step with it (wiring).
func (s *MemoryStore) SetPlanMirror(fn PlanMirrorFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mirror = fn
}

// mirrorLocked calls the hook for a plan that has a mirror. Caller holds the lock.
func (s *MemoryStore) mirrorLocked(p Plan) {
	if s.mirror == nil {
		return
	}
	if m, ok := MirrorOf(p); ok {
		s.mirror(m, p.UpdatedAt)
	}
}

type memberKey struct {
	kind string
	id   uuid.UUID
}

// SetFoundingOffer implements Store.
func (s *MemoryStore) SetFoundingOffer(_ context.Context, o FoundingOffer, _ *uuid.UUID, _ time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.offer = &o
	return nil
}

// Founding implements Store.
func (s *MemoryStore) Founding(_ context.Context, kind string, subscriberID uuid.UUID) (FoundingStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := FoundingStatus{Offer: DefaultFoundingOffer(), Taken: len(s.members)}
	if s.offer != nil {
		st.Offer = *s.offer
	}
	waiting := map[memberKey]bool{}
	for _, x := range s.subs {
		key := memberKey{x.SubscriberKind, x.SubscriberID}
		if _, member := s.members[key]; x.Status == StatusPendingPayment && x.Founding && !member {
			waiting[key] = true
		}
	}
	st.Taken += len(waiting)
	if until, ok := s.members[memberKey{kind, subscriberID}]; ok && subscriberID != uuid.Nil {
		st.Member, st.LockedUntil = true, until
	}
	return st, nil
}

// claimLocked gives the subscriber of x a founding place. Caller holds the lock.
func (s *MemoryStore) claimLocked(x Subscription, until time.Time) {
	key := memberKey{x.SubscriberKind, x.SubscriberID}
	if s.members == nil {
		s.members = map[memberKey]time.Time{}
	}
	if _, ok := s.members[key]; !ok {
		s.members[key] = until.UTC()
	}
}
