// Package subscriptions is the paid plans of professionals and
// organisations.
//
// There is no stored payment method and nothing is ever charged
// automatically. A request is an invoice: the subscription waits as
// PENDING_PAYMENT with an invoice number and the amount. It is paid either
// outside the platform (for example by bank transfer, quoting the invoice
// number) and recorded by a finance administrator (Approve), or, when a
// payment gateway is configured (API 0.42.0, modules/payments), online on
// the provider's hosted page, confirmed by its signed webhook
// (ActivatePaid). Both activate through the same path (activate):
//
//	PENDING_PAYMENT -> ACTIVE (payment recorded; starts_at, ends_at)
//	                -> REJECTED (administrator, with a reason)
//	                -> CANCELLED (subscriber, while pending; or administrator)
//	ACTIVE          -> EXPIRED (ends_at passed; the worker's sweep, and every
//	                   read treats a past ends_at as EXPIRED at once)
//	                -> CANCELLED (administrator, with a reason and whether a
//	                   pro-rata refund is due; or a full refund through the
//	                   gateway, RecordRefund)
//
// A period is QUARTERLY (3 months) or YEARLY (1 year). Renewal opens 30 days
// before the end: it is a new PENDING_PAYMENT subscription (renewal_of) that
// starts when the current one ends, invoiced and paid like the first.
//
// A plan's limits (Feature) are shown with the subscriber's usage. A plan
// with a package_code grants the listing package of that code in the
// subscription's market for the paid period (an INVOICE assignment, written
// in the activation's transaction through the store's entitlement hook);
// that package's listing limit is what listing management enforces.
package subscriptions

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"rightproperty365.com/backend/internal/platform/adminaudit"
)

// Subscription statuses.
const (
	StatusPendingPayment = "PENDING_PAYMENT"
	StatusActive         = "ACTIVE"
	StatusExpired        = "EXPIRED"
	StatusRejected       = "REJECTED"
	StatusCancelled      = "CANCELLED"
)

// Statuses returns every subscription status.
func Statuses() []string {
	return []string{StatusPendingPayment, StatusActive, StatusExpired, StatusRejected, StatusCancelled}
}

// Billing periods. ONE_OFF is a single purchase (a check, a post), kept on
// the books for 30 days.
const (
	PeriodOneOff      = "ONE_OFF"
	PeriodWeekly      = "WEEKLY"
	PeriodFortnightly = "FORTNIGHTLY"
	PeriodMonthly     = "MONTHLY"
	PeriodTwoMonths   = "TWO_MONTHS"
	PeriodQuarterly   = "QUARTERLY"
	PeriodYearly      = "YEARLY"
)

// Periods returns the billing periods, shortest first.
func Periods() []string {
	return []string{PeriodOneOff, PeriodWeekly, PeriodFortnightly, PeriodMonthly, PeriodTwoMonths, PeriodQuarterly, PeriodYearly}
}

// periodsMessage is the validation message of a period.
func periodsMessage() string { return "must be one of " + strings.Join(Periods(), ", ") }

var periodLabels = map[string]string{
	PeriodOneOff: "One-off", PeriodWeekly: "1 week", PeriodFortnightly: "2 weeks", PeriodMonthly: "1 month",
	PeriodTwoMonths: "2 months", PeriodQuarterly: "3 months", PeriodYearly: "1 year",
}

// PeriodLabel is how a period is shown.
func PeriodLabel(period string) string {
	if l, ok := periodLabels[period]; ok {
		return l
	}
	return period
}

// End returns when a period that starts at start ends. WEEKLY, FORTNIGHTLY
// and ONE_OFF are 7, 14 and 30 days. The others are 1, 2, 3 or 12 calendar
// months later, kept inside the target month (30 November + 3 months is the
// end of February, not 2 March; 29 February + 1 year is 28 February).
func End(period string, start time.Time) time.Time {
	switch period {
	case PeriodWeekly:
		return start.AddDate(0, 0, 7)
	case PeriodFortnightly:
		return start.AddDate(0, 0, 14)
	case PeriodOneOff:
		return start.AddDate(0, 0, 30)
	}
	months := 3
	switch period {
	case PeriodMonthly:
		months = 1
	case PeriodTwoMonths:
		months = 2
	case PeriodYearly:
		months = 12
	}
	end := start.AddDate(0, months, 0)
	target := (int(start.Month())-1+months)%12 + 1
	for int(end.Month()) != target {
		end = end.AddDate(0, 0, -1)
	}
	return end
}

// Plan categories (API 0.70.0). A subscriber holds one LISTINGS plan at a
// time, and it sets how many listings they may have live. Plans of the other
// categories are held beside it; what they give is delivered by the team once
// the payment is approved.
const (
	CategoryListings  = "LISTINGS"
	CategoryHosting   = "HOSTING"
	CategoryDirectory = "DIRECTORY"
	CategorySeeker    = "SEEKER"
	CategoryCheck     = "CHECK"
	CategoryAddon     = "ADDON"
)

// Categories returns the plan categories in the order they are shown.
func Categories() []string {
	return []string{CategoryListings, CategoryHosting, CategoryDirectory, CategorySeeker, CategoryCheck, CategoryAddon}
}

var categoryLabels = map[string]string{
	CategoryListings: "Listings", CategoryHosting: "Hosts, venues and developments", CategoryDirectory: "Directory profiles",
	CategorySeeker: "Property seekers", CategoryCheck: "Checks and verification", CategoryAddon: "Add-ons",
}

// CategoryLabel is how a category is shown.
func CategoryLabel(c string) string {
	if l, ok := categoryLabels[c]; ok {
		return l
	}
	return c
}

// heldOnce reports whether a subscriber holds at most one paid period of a
// plan of the category at a time (a second is a renewal). Checks, add-ons
// and hosting fees can be bought again while one runs.
func heldOnce(category string) bool {
	return category == CategoryListings || category == CategoryDirectory || category == CategorySeeker
}

// Subscriber kinds (and the plans they may take).
const (
	KindIndividual   = "INDIVIDUAL"
	KindOrganisation = "ORGANISATION"
	// KindAny is a plan a person takes for themselves or, naming an
	// organisation they own, for it (API 0.70.0). A subscription is always
	// INDIVIDUAL or ORGANISATION.
	KindAny = "ANY"
)

// Plan statuses.
const (
	PlanActive  = "ACTIVE"
	PlanRetired = "RETIRED"
)

// Who did something.
const (
	ActorSubscriber = "SUBSCRIBER"
	ActorAdmin      = "ADMIN"
	ActorSystem     = "SYSTEM"
	// ActorGateway is the payment gateway (a verified webhook).
	ActorGateway = "GATEWAY"
)

// History actions (subscription_events.action).
const (
	ActionRequested        = "REQUESTED"
	ActionRenewalRequested = "RENEWAL_REQUESTED"
	ActionCancelled        = "CANCELLED"
	ActionPaymentRecorded  = "PAYMENT_RECORDED"
	ActionActivated        = "ACTIVATED"
	ActionRejected         = "REJECTED"
	ActionExpired          = "EXPIRED"
	// ActionRefunded is money returned through the payment gateway.
	ActionRefunded = "REFUNDED"
	// ActionInvoiced is a renewal created by a finance administrator's
	// invoice (API 0.47.0, modules/invoices). No subscription-invoice email
	// is sent for it: the invoice sends its own renewal-invoice email.
	ActionInvoiced = "INVOICED"
)

// Outbox events (aggregate "subscription"; payload subscription_id and
// occurred_at). The worker emails the person who asked for the subscription.
const (
	EventRequested = "SUBSCRIPTION_REQUESTED"
	EventActivated = "SUBSCRIPTION_ACTIVATED"
	EventRejected  = "SUBSCRIPTION_REJECTED"
	EventCancelled = "SUBSCRIPTION_CANCELLED"
	EventExpired   = "SUBSCRIPTION_EXPIRED"
	// EventEndingSoon is the one reminder before an ACTIVE subscription
	// with no renewal ends (API 0.75.0).
	EventEndingSoon = "SUBSCRIPTION_ENDING_SOON"

	AggregateSubscription = "subscription"
)

// EventTypes lists the outbox events of this module.
func EventTypes() []string {
	return []string{EventRequested, EventActivated, EventRejected, EventCancelled, EventExpired, EventEndingSoon}
}

// Plan feature codes. A limit of nil means unlimited.
const (
	FeatureMaxActiveListings   = "MAX_ACTIVE_LISTINGS"
	FeatureMaxFeaturedListings = "MAX_FEATURED_LISTINGS"
	FeatureMaxTeamMembers      = "MAX_TEAM_MEMBERS"
)

var featureLabels = map[string]string{
	FeatureMaxActiveListings:   "Active listings",
	FeatureMaxFeaturedListings: "Featured listings",
	FeatureMaxTeamMembers:      "Team members",
}

// FeatureCodes returns the feature codes a plan may list.
func FeatureCodes() []string {
	return []string{FeatureMaxActiveListings, FeatureMaxFeaturedListings, FeatureMaxTeamMembers}
}

// FeatureLabel is how a feature is shown.
func FeatureLabel(code string) string {
	if l, ok := featureLabels[code]; ok {
		return l
	}
	return code
}

// Limits.
const (
	// RenewalWindow is how long before the end a renewal may be asked for.
	RenewalWindow    = 30 * 24 * time.Hour
	MaxNameRunes     = 120
	MaxDescription   = 2000
	MaxBenefits      = 20
	MaxBenefitRunes  = 200
	MaxReasonRunes   = 1000
	MaxNoteRunes     = 1000
	MaxReferenceLen  = 100
	MaxFeatureLimit  = 1000000
	MaxUnits         = 100000
	MaxUnitLabel     = 30
	MaxCodeLen       = 48
	DefaultPageSize  = 20
	MaxPageSize      = 100
	InvoicePrefix    = "RPS"
	PaymentDayLayout = "2006-01-02"
)

// PaymentInstructions is what every invoice says about paying it.
const PaymentInstructions = "Pay by bank transfer, or by another method stated on your invoice, into the account named on the invoice we sent you, " +
	"quoting the invoice number. Your subscription starts once we have recorded the payment. Nothing is charged automatically."

// Error codes of this module's endpoints.
const (
	CodePlanNotFound         = "PLAN_NOT_FOUND"
	CodePlanNotAvailable     = "PLAN_NOT_AVAILABLE"
	CodePlanRetired          = "PLAN_RETIRED"
	CodePlanNotEligible      = "PLAN_NOT_ELIGIBLE"
	CodePriceNotAvailable    = "PRICE_NOT_AVAILABLE"
	CodeSubscriptionNotFound = "SUBSCRIPTION_NOT_FOUND"
	CodeSubscriptionState    = "SUBSCRIPTION_STATE_CONFLICT"
	CodePendingExists        = "SUBSCRIPTION_PENDING_EXISTS"
	CodeActiveExists         = "SUBSCRIPTION_ACTIVE_EXISTS"
	CodeRenewalNotOpen       = "RENEWAL_NOT_OPEN"
	CodePaymentTooLow        = "PAYMENT_AMOUNT_TOO_LOW"
	CodeNotOrganisationOwner = "NOT_ORGANISATION_OWNER"
	CodePaymentMismatch      = "PAYMENT_MISMATCH"
	CodeOfferEnded           = "PLAN_OFFER_ENDED"
)

// Errors, mapped to HTTP by the handler.
var (
	ErrPlanNotFound     = errors.New("plan not found")
	ErrPlanNotAvailable = errors.New("the plan is retired")
	ErrPlanRetired      = errors.New("a retired plan cannot be changed")
	ErrNotEligible      = errors.New("the caller may not take this plan")
	ErrPriceMissing     = errors.New("the plan has no price for this currency and period")
	ErrNotFound         = errors.New("subscription not found")
	ErrState            = errors.New("the subscription's status does not allow this")
	ErrPendingExists    = errors.New("a subscription already waits for payment")
	ErrActiveExists     = errors.New("the subscriber already has an active subscription")
	ErrRenewalNotOpen   = errors.New("renewal is not open")
	ErrPaymentTooLow    = errors.New("the payment is less than the invoice")
	ErrNotOwner         = errors.New("only the organisation's owner may do this")
	// ErrPaymentMismatch is a gateway payment whose amount or currency is
	// not the invoice's.
	ErrPaymentMismatch = errors.New("the payment does not match the invoice")
	// ErrOfferEnded: the plan's offer ended (Plan.OfferEndsOn has passed).
	ErrOfferEnded = errors.New("the plan's offer has ended")
)

// ValidationError carries per-field messages for a 400 response.
type ValidationError struct{ Fields map[string]string }

func (e *ValidationError) Error() string { return "validation failed" }

// Feature is one limit of a plan; Limit nil is unlimited.
type Feature struct {
	Code  string `json:"code"`
	Limit *int   `json:"limit"`
}

// Price is a plan's price in one currency for one period. Amount has two
// decimals ("25.00").
type Price struct {
	CurrencyCode string `json:"currency_code"`
	Period       string `json:"period"`
	Amount       string `json:"amount"`
	// FoundingAmount is the founding price beside the standard one ("" for
	// none; API 0.63.0). It is below Amount.
	FoundingAmount string `json:"founding_amount,omitempty"`
}

// Plan is a subscription plan.
type Plan struct {
	ID             uuid.UUID
	Name           string
	Description    string
	SubscriberKind string
	EligibleRoles  []string
	Features       []Feature
	Benefits       []string
	Prices         []Price
	Status         string
	SortOrder      int
	// PackageCode is the listing package a paid subscription grants (""
	// for none).
	PackageCode string
	// Code is the plan's stable code ("" for a plan made by hand; API
	// 0.70.0): the fees schedule is loaded by it.
	Code string
	// Category is what kind of fee the plan is (Categories).
	Category string
	// UnitLabel is what the price is per ("property", "person"; "" for a
	// flat price). A plan with one is bought in a quantity from MinUnits to
	// MaxUnits (nil: no upper limit), and its price is multiplied by it.
	UnitLabel string
	MinUnits  int
	MaxUnits  *int
	// OfferEndsOn is the last day (UTC) the plan can be taken (nil: open).
	OfferEndsOn *time.Time
	CreatedBy   *uuid.UUID
	CreatedAt   time.Time
	UpdatedAt   time.Time
	RetiredAt   *time.Time
}

// PerUnit reports whether the plan is priced per unit.
func (p Plan) PerUnit() bool { return p.UnitLabel != "" }

// normalise fills what a plan written before API 0.70.0 leaves empty.
func (p *Plan) normalise() {
	if p.Category == "" {
		p.Category = CategoryListings
	}
	if p.MinUnits < 1 {
		p.MinUnits = 1
	}
}

// OfferOpen reports whether the plan can still be taken at now.
func (p Plan) OfferOpen(now time.Time) bool {
	if p.OfferEndsOn == nil {
		return true
	}
	y, m, d := now.UTC().Date()
	return !time.Date(y, m, d, 0, 0, 0, 0, time.UTC).After(*p.OfferEndsOn)
}

// QuantityError explains a quantity the plan does not take ("" when fine).
func (p Plan) QuantityError(quantity int) string {
	switch {
	case !p.PerUnit() && quantity != 1:
		return "must be 1: this plan is not priced per unit"
	case p.PerUnit() && p.MaxUnits != nil && (quantity < p.MinUnits || quantity > *p.MaxUnits):
		return fmt.Sprintf("must be between %d and %d for this plan", p.MinUnits, *p.MaxUnits)
	case p.PerUnit() && (quantity < p.MinUnits || quantity > MaxUnits):
		return fmt.Sprintf("must be at least %d for this plan", p.MinUnits)
	}
	return ""
}

// PriceFor returns the plan's price in a currency for a period.
func (p Plan) PriceFor(currency, period string) (Price, bool) {
	for _, pr := range p.Prices {
		if pr.CurrencyCode == currency && pr.Period == period {
			return pr, true
		}
	}
	return Price{}, false
}

// Limit returns the limit of a feature: (nil, true) unlimited, (_, false)
// when the plan does not list it.
func (p Plan) Limit(code string) (*int, bool) {
	for _, f := range p.Features {
		if f.Code == code {
			return f.Limit, true
		}
	}
	return nil, false
}

// Who recorded a payment.
const (
	RecordedByAdmin   = "ADMIN"
	RecordedByGateway = "GATEWAY"
)

// Payment is what the administrator, or the payment gateway, recorded.
type Payment struct {
	Reference      string
	Amount         string
	ReceivedOn     string // YYYY-MM-DD
	Note           string
	RecordedBy     *uuid.UUID
	RecordedByName string
	// RecordedByKind is RecordedByAdmin or RecordedByGateway; Provider is
	// the gateway's name ("" for an administrator).
	RecordedByKind string
	Provider       string
}

// Entitlement is what a change does to the subscriber's listing package
// (applied by the store, in the change's transaction, through the hook set
// with SetEntitlements).
type Entitlement struct {
	// Grant gives the package PackageCode for the subscription's period;
	// otherwise the package the subscription granted ends.
	Grant       bool
	PackageCode string
	// Mirror is the plan the package mirrors (API 0.63.0): the country's
	// package is created from it when it does not exist yet. Nil for none.
	Mirror *PlanMirror
	// ListingLimit is the number of listings paid for (a plan priced per
	// property; API 0.70.0). Nil: the package's own limit.
	ListingLimit *int
}

// EntitlementFunc applies an entitlement in memory.
type EntitlementFunc func(x Subscription, e Entitlement, at time.Time) error

// Subscription is one subscription (or a request for one).
type Subscription struct {
	ID              uuid.UUID
	InvoiceNumber   string
	PlanID          uuid.UUID
	PlanName        string
	Period          string
	Status          string
	SubscriberKind  string
	SubscriberID    uuid.UUID
	SubscriberName  string
	OrganisationID  *uuid.UUID
	RequestedBy     *uuid.UUID
	RequestedByName string
	MarketCode      string
	CurrencyCode    string
	Amount          string
	// Quantity is how many units were invoiced (1 for a flat price),
	// UnitLabel what a unit is and Category the plan's category, as they
	// were when it was requested (API 0.70.0).
	Quantity  int
	UnitLabel string
	Category  string
	// Founding: invoiced at the plan's founding price (API 0.63.0).
	Founding        bool
	RenewalOf       *uuid.UUID
	StartsAt        *time.Time
	EndsAt          *time.Time
	ActivatedAt     *time.Time
	Payment         *Payment
	RejectedAt      *time.Time
	RejectionReason string
	CancelledAt     *time.Time
	CancelReason    string
	CancelledBy     string
	RefundDue       bool
	RefundNote      string
	ExpiredAt       *time.Time
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// EffectiveStatus is the status as of now: an ACTIVE subscription whose end
// has passed is EXPIRED even before the sweep has recorded it.
func (s Subscription) EffectiveStatus(now time.Time) string {
	if s.Status == StatusActive && s.EndsAt != nil && !now.Before(*s.EndsAt) {
		return StatusExpired
	}
	return s.Status
}

// Current reports whether the subscription is in force at now.
func (s Subscription) Current(now time.Time) bool {
	return s.EffectiveStatus(now) == StatusActive && s.StartsAt != nil && !now.Before(*s.StartsAt)
}

// Upcoming reports whether the subscription is paid and starts later (a
// renewal waiting for the current period to end).
func (s Subscription) Upcoming(now time.Time) bool {
	return s.EffectiveStatus(now) == StatusActive && s.StartsAt != nil && now.Before(*s.StartsAt)
}

// RenewalOpensAt is when a renewal may be asked for (nil when not ACTIVE).
func (s Subscription) RenewalOpensAt() *time.Time {
	if s.Status != StatusActive || s.EndsAt == nil {
		return nil
	}
	t := s.EndsAt.Add(-RenewalWindow)
	// A period shorter than the window can be renewed from its start.
	if s.StartsAt != nil && t.Before(*s.StartsAt) {
		t = *s.StartsAt
	}
	return &t
}

// normalise fills what a subscription written before API 0.70.0 leaves empty.
func (s *Subscription) normalise() {
	if s.Category == "" {
		s.Category = CategoryListings
	}
	if s.Quantity < 1 {
		s.Quantity = 1
	}
}

// sameHolding reports whether two subscriptions are periods of the same
// thing for their subscriber: the one LISTINGS plan, or the same plan.
func sameHolding(a, b Subscription) bool {
	a.normalise()
	b.normalise()
	if a.Category == CategoryListings || b.Category == CategoryListings {
		return a.Category == b.Category
	}
	return a.PlanID == b.PlanID
}

// conflict is why x cannot be requested beside the subscriber's existing
// subscriptions (nil when it can). A renewal is refused by a period already
// paid for later; a first request by one in force.
func conflict(existing []Subscription, x Subscription, renewal bool, now time.Time) error {
	x.normalise()
	for _, e := range existing {
		if !sameHolding(e, x) {
			continue
		}
		switch {
		case e.Status == StatusPendingPayment:
			return ErrPendingExists
		case !heldOnce(x.Category):
		case renewal && e.Upcoming(now), !renewal && e.EffectiveStatus(now) == StatusActive:
			return ErrActiveExists
		}
	}
	return nil
}

// MulAmount multiplies a decimal amount by a quantity (two decimals).
func MulAmount(amount string, quantity int) string {
	r, ok := new(big.Rat).SetString(amount)
	if !ok {
		return amount
	}
	return r.Mul(r, big.NewRat(int64(quantity), 1)).FloatString(2)
}

// ListingLimit is the number of live listings the subscription itself pays
// for: its quantity, for a LISTINGS plan priced per property. ok is false
// when the plan's own limit applies.
func (s Subscription) ListingLimit() (int, bool) {
	if s.UnitLabel == "" || (s.Category != "" && s.Category != CategoryListings) {
		return 0, false
	}
	return max(s.Quantity, 1), true
}

// Event is one entry of a subscription's history.
type Event struct {
	ID             uuid.UUID
	SubscriptionID uuid.UUID
	Action         string
	ActorType      string
	ActorUserID    *uuid.UUID
	ActorName      string
	Note           string
	At             time.Time
}

// NewEvent returns a history entry with a fresh ID.
func NewEvent(subscriptionID uuid.UUID, action, actorType string, actorID uuid.UUID, actorName, note string, at time.Time) Event {
	var actor *uuid.UUID
	if actorID != uuid.Nil {
		a := actorID
		actor = &a
	}
	return Event{ID: uuid.New(), SubscriptionID: subscriptionID, Action: action, ActorType: actorType, ActorUserID: actor,
		ActorName: actorName, Note: note, At: at}
}

// Change is what a change to a subscription writes with it.
type Change struct {
	Events []Event
	Audit  *adminaudit.Event
	// Outbox is the event type to write ("" for none).
	Outbox string
	// Entitlement is applied with the change when not nil.
	Entitlement *Entitlement
	// ClaimFounding gives the subscriber a founding place until this time
	// (unless they hold one already) when not nil.
	ClaimFounding *time.Time
}

// Filter selects subscriptions. Empty fields match everything.
type Filter struct {
	Status         string
	PlanID         *uuid.UUID
	Market         string
	Period         string
	SubscriberKind string
	// Subscribers limits the list to these subscriber IDs (any kind).
	Subscribers []uuid.UUID
	// CreatedFrom and CreatedTo bound created_at ([from, to); zero: open);
	// Markets keeps these market codes (nil: every market).
	CreatedFrom, CreatedTo time.Time
	Markets                []string
	// Q matches the invoice number or the subscriber's name.
	Q             string
	Limit, Offset int
}

// Store persists plans and subscriptions.
type Store interface {
	// NextInvoiceNumber returns a fresh RPS-<year>-<6 digits> number.
	NextInvoiceNumber(ctx context.Context, year int) (string, error)

	CreatePlan(ctx context.Context, p Plan, audit adminaudit.Event) error
	// Plan returns a plan, or ErrPlanNotFound.
	Plan(ctx context.Context, id uuid.UUID) (Plan, error)
	// Plans returns the plans ordered by sort order then name.
	Plans(ctx context.Context, includeRetired bool) ([]Plan, error)
	// ChangePlan locks the plan, calls change with a copy and saves it
	// (prices replaced) with the audit record.
	ChangePlan(ctx context.Context, id uuid.UUID, change func(p *Plan) (adminaudit.Event, error)) (Plan, error)

	// CreateSubscription locks the subscriber's subscriptions, calls check
	// with them, and stores s with its history entry and the outbox event.
	// ErrPendingExists when another one waits for payment.
	CreateSubscription(ctx context.Context, s Subscription, ev Event, check func(existing []Subscription) error) error
	// Subscription returns one, or ErrNotFound.
	Subscription(ctx context.Context, id uuid.UUID) (Subscription, error)
	// Subscriptions returns one page, newest first, and the total.
	Subscriptions(ctx context.Context, f Filter) ([]Subscription, int, error)
	// ChangeSubscription locks the subscription, calls change with a copy
	// and saves it with what change returns.
	ChangeSubscription(ctx context.Context, id uuid.UUID, change func(s *Subscription) (Change, error)) (Subscription, error)
	// Events returns a subscription's history, oldest first.
	Events(ctx context.Context, id uuid.UUID) ([]Event, error)
	// ExpireDue marks every ACTIVE subscription whose end is at or before
	// now EXPIRED, with its history entry and outbox event, and returns them.
	ExpireDue(ctx context.Context, now time.Time) ([]Subscription, error)
	// NotifyEnding marks, once, every ACTIVE subscription that ends after
	// now and by until and has no renewal (waiting for payment or active),
	// writes EventEndingSoon for each and returns them.
	NotifyEnding(ctx context.Context, now, until time.Time) ([]Subscription, error)
	// RenewalDue returns the ACTIVE subscriptions with a period (not
	// one-off) that end after now and by until, have no renewal and were
	// not handled by MarkRenewalDrafted yet.
	RenewalDue(ctx context.Context, now, until time.Time) ([]Subscription, error)
	// MarkRenewalDrafted records that the automatic renewal invoice of a
	// subscription was drafted or deliberately skipped: it is not tried again.
	MarkRenewalDrafted(ctx context.Context, id uuid.UUID, at time.Time) error
	// ActiveListings counts the subscriber's published, unexpired listings:
	// an organisation's, or a person's own (direct owner or assigned agent).
	ActiveListings(ctx context.Context, kind string, subscriberID uuid.UUID, now time.Time) (int, error)

	// Founding returns the founding offer, the places taken and whether the
	// subscriber (uuid.Nil: nobody) holds one.
	Founding(ctx context.Context, kind string, subscriberID uuid.UUID) (FoundingStatus, error)
	// SetFoundingOffer stores the founding offer.
	SetFoundingOffer(ctx context.Context, o FoundingOffer, by *uuid.UUID, at time.Time) error
}

// ---------------------------------------------------------------------------
// Money: decimal strings with at most two decimals, compared exactly.
// ---------------------------------------------------------------------------

var amountRe = regexp.MustCompile(`^[0-9]{1,12}(\.[0-9]{1,2})?$`)

// ParseAmount checks a positive amount with at most two decimals and returns
// it with exactly two ("25" -> "25.00").
func ParseAmount(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if !amountRe.MatchString(raw) {
		return "", false
	}
	r, ok := new(big.Rat).SetString(raw)
	if !ok || r.Sign() <= 0 {
		return "", false
	}
	return r.FloatString(2), true
}

// CompareAmounts compares two decimal amounts (-1, 0, 1).
func CompareAmounts(a, b string) int {
	ra, okA := new(big.Rat).SetString(a)
	rb, okB := new(big.Rat).SetString(b)
	if !okA || !okB {
		return strings.Compare(a, b)
	}
	return ra.Cmp(rb)
}

// SumAmounts adds decimal amounts and returns the total with two decimals.
func SumAmounts(amounts ...string) string {
	total := new(big.Rat)
	for _, a := range amounts {
		if r, ok := new(big.Rat).SetString(a); ok {
			total.Add(total, r)
		}
	}
	return total.FloatString(2)
}

func invoiceNumber(year, n int) string { return fmt.Sprintf("%s-%04d-%06d", InvoicePrefix, year, n) }
