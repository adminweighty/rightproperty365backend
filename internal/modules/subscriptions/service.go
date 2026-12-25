package subscriptions

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"rightproperty365.com/backend/internal/modules/identity"
	"rightproperty365.com/backend/internal/platform/adminaudit"
	"rightproperty365.com/backend/internal/platform/auth"
)

// PlanAdminRoles manage the plans (the pricing packages) and the founding
// offer: SUPER_ADMIN, FINANCE_ADMIN and, since API 0.65.1, PLATFORM_ADMIN.
// Money decisions (payments, approvals, refunds) stay with DecisionRoles.
func PlanAdminRoles() []string {
	return []string{auth.PlatformSuperAdmin, auth.PlatformFinanceAdmin, auth.PlatformAdmin}
}

// ReadRoles may list and open subscriptions: SUPER_ADMIN, FINANCE_ADMIN,
// PLATFORM_ADMIN and SUPPORT (read-only for the last two).
func ReadRoles() []string {
	return []string{auth.PlatformSuperAdmin, auth.PlatformFinanceAdmin, auth.PlatformAdmin, auth.PlatformSupport}
}

// DecisionRoles record payments, approve, reject and cancel subscriptions:
// SUPER_ADMIN, PLATFORM_ADMIN and FINANCE_ADMIN (PLATFORM_ADMIN since API
// 0.70.0: every payment and package is approved by hand).
func DecisionRoles() []string {
	return []string{auth.PlatformSuperAdmin, auth.PlatformAdmin, auth.PlatformFinanceAdmin}
}

// PlanRoles are the account roles a plan may be offered to: every
// selectable role (the property seekers' too, for the seeker plans).
func PlanRoles() []string { return identity.SelectableAccountRoles() }

// ProfessionalRoles are the selectable roles except the property seekers'.
func ProfessionalRoles() []string {
	var out []string
	for _, r := range identity.SelectableAccountRoles() {
		if !identity.IsSeekerRole(r) {
			out = append(out, r)
		}
	}
	return out
}

// Deps are the service's collaborators.
type Deps struct {
	Store Store
	// Currency returns the currency of a market (false for an unknown one).
	Currency func(ctx context.Context, marketCode string) (string, bool, error)
	Logger   *slog.Logger
	Now      func() time.Time
}

// Service is the subscriptions use cases.
type Service struct {
	d Deps
	// online is the payment gateway's name ("": online payment is off).
	online string
}

// SetOnlinePayment records the configured payment gateway ("" for none):
// views then offer online payment of pending invoices (wiring).
func (s *Service) SetOnlinePayment(provider string) { s.online = provider }

// OnlinePayment returns the payment gateway's name ("": off).
func (s *Service) OnlinePayment() string { return s.online }

// NewService builds the service.
func NewService(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	return &Service{d: d}
}

func (s *Service) now() time.Time { return s.d.Now().UTC().Truncate(time.Microsecond) }

// Store returns the store (wiring and tests).
func (s *Service) Store() Store { return s.d.Store }

// ---------------------------------------------------------------------------
// Plans
// ---------------------------------------------------------------------------

// PlanInput is the body of POST and PATCH /v1/admin/subscription-plans.
// On PATCH every field is optional; prices, features and benefits replace
// the whole list.
type PlanInput struct {
	Name           *string    `json:"name"`
	Description    *string    `json:"description"`
	SubscriberKind *string    `json:"subscriber_kind"`
	EligibleRoles  *[]string  `json:"eligible_roles"`
	Features       *[]Feature `json:"features"`
	Benefits       *[]string  `json:"benefits"`
	Prices         *[]Price   `json:"prices"`
	SortOrder      *int       `json:"sort_order"`
	// PackageCode is the listing package a paid subscription grants (""
	// clears it).
	PackageCode *string `json:"package_code"`
	// API 0.70.0. Code "" clears it. UnitLabel "" makes the price flat.
	// MaxUnits 0 means no upper limit. OfferEndsOn is YYYY-MM-DD, "" for
	// none.
	Code        *string `json:"code"`
	Category    *string `json:"category"`
	UnitLabel   *string `json:"unit_label"`
	MinUnits    *int    `json:"min_units"`
	MaxUnits    *int    `json:"max_units"`
	OfferEndsOn *string `json:"offer_ends_on"`
}

var (
	currencyRe    = regexp.MustCompile(`^[A-Z]{3}$`)
	packageCodeRe = regexp.MustCompile(`^[A-Z][A-Z0-9_]{1,31}$`)
	planCodeRe    = regexp.MustCompile(`^[A-Z][A-Z0-9_]{1,47}$`)
)

func runes(s string) int { return utf8.RuneCountInString(s) }

// apply validates in and applies it to p (create: every required field must
// be present).
func applyPlan(p *Plan, in PlanInput, create bool) error {
	fields := map[string]string{}
	p.normalise()
	if in.Name != nil {
		p.Name = strings.TrimSpace(*in.Name)
	}
	if (create || in.Name != nil) && (p.Name == "" || runes(p.Name) > MaxNameRunes) {
		fields["name"] = "is required (at most 120 characters)"
	}
	if in.Description != nil {
		p.Description = strings.TrimSpace(*in.Description)
		if runes(p.Description) > MaxDescription {
			fields["description"] = "must be at most 2000 characters"
		}
	}
	if in.SubscriberKind != nil {
		p.SubscriberKind = strings.ToUpper(strings.TrimSpace(*in.SubscriberKind))
	}
	if (create || in.SubscriberKind != nil) && p.SubscriberKind != KindIndividual && p.SubscriberKind != KindOrganisation && p.SubscriberKind != KindAny {
		fields["subscriber_kind"] = "must be INDIVIDUAL, ORGANISATION or ANY"
	}
	if in.EligibleRoles != nil {
		p.EligibleRoles = nil
		allowed := PlanRoles()
		for _, r := range *in.EligibleRoles {
			r = strings.ToUpper(strings.TrimSpace(r))
			switch {
			case !slices.Contains(allowed, r):
				fields["eligible_roles"] = "must be account roles (" + strings.Join(allowed, ", ") + ")"
			case slices.Contains(p.EligibleRoles, r):
				fields["eligible_roles"] = "must not repeat a role"
			default:
				p.EligibleRoles = append(p.EligibleRoles, r)
			}
		}
	}
	if (create || in.EligibleRoles != nil) && len(p.EligibleRoles) == 0 && fields["eligible_roles"] == "" {
		fields["eligible_roles"] = "must list at least one role"
	}
	if in.Features != nil {
		p.Features = []Feature{}
		for _, f := range *in.Features {
			code := strings.ToUpper(strings.TrimSpace(f.Code))
			switch {
			case !slices.Contains(FeatureCodes(), code):
				fields["features"] = "codes must be one of " + strings.Join(FeatureCodes(), ", ")
			case f.Limit != nil && (*f.Limit < 0 || *f.Limit > MaxFeatureLimit):
				fields["features"] = "a limit must be between 0 and 1000000, or null for unlimited"
			default:
				for _, have := range p.Features {
					if have.Code == code {
						fields["features"] = "must not repeat a code"
					}
				}
				p.Features = append(p.Features, Feature{Code: code, Limit: f.Limit})
			}
		}
	}
	if in.Benefits != nil {
		p.Benefits = []string{}
		for _, b := range *in.Benefits {
			b = strings.TrimSpace(b)
			if b == "" || runes(b) > MaxBenefitRunes {
				fields["benefits"] = "each benefit must be 1 to 200 characters"
				continue
			}
			p.Benefits = append(p.Benefits, b)
		}
		if len(p.Benefits) > MaxBenefits {
			fields["benefits"] = "at most 20 benefits"
		}
	}
	if in.Prices != nil {
		p.Prices = []Price{}
		for _, pr := range *in.Prices {
			cur, period := strings.ToUpper(strings.TrimSpace(pr.CurrencyCode)), strings.ToUpper(strings.TrimSpace(pr.Period))
			amount, ok := ParseAmount(pr.Amount)
			switch {
			case !currencyRe.MatchString(cur):
				fields["prices"] = "currency_code must be an ISO 4217 code"
			case !slices.Contains(Periods(), period):
				fields["prices"] = "period " + periodsMessage()
			case !ok:
				fields["prices"] = "amount must be a positive number with at most two decimals, as a string"
			default:
				if _, dup := p.PriceFor(cur, period); dup {
					fields["prices"] = "one price per currency and period"
				}
				next := Price{CurrencyCode: cur, Period: period, Amount: amount}
				if raw := strings.TrimSpace(pr.FoundingAmount); raw != "" {
					founding, ok := ParseAmount(raw)
					if !ok || CompareAmounts(founding, amount) >= 0 {
						fields["prices"] = "founding_amount must be a positive amount below the price, as a string"
					}
					next.FoundingAmount = founding
				}
				p.Prices = append(p.Prices, next)
			}
		}
	}
	if (create || in.Prices != nil) && len(p.Prices) == 0 && fields["prices"] == "" {
		fields["prices"] = "must list at least one price"
	}
	if in.SortOrder != nil {
		p.SortOrder = *in.SortOrder
	}
	if in.PackageCode != nil {
		code := strings.ToUpper(strings.TrimSpace(*in.PackageCode))
		if code != "" && !packageCodeRe.MatchString(code) {
			fields["package_code"] = "must be a listing package code such as BUSINESS (A-Z, 0-9 and _), or empty for none"
		}
		p.PackageCode = code
	}
	if in.Code != nil {
		p.Code = strings.ToUpper(strings.TrimSpace(*in.Code))
		if p.Code != "" && !planCodeRe.MatchString(p.Code) {
			fields["code"] = "must be 2 to 48 characters: A-Z, 0-9 and _, starting with a letter (or empty for none)"
		}
	}
	if in.Category != nil {
		p.Category = strings.ToUpper(strings.TrimSpace(*in.Category))
		if !slices.Contains(Categories(), p.Category) {
			fields["category"] = "must be one of " + strings.Join(Categories(), ", ")
		}
	}
	if in.UnitLabel != nil {
		p.UnitLabel = strings.ToLower(strings.TrimSpace(*in.UnitLabel))
		if runes(p.UnitLabel) > MaxUnitLabel {
			fields["unit_label"] = "must be at most 30 characters (what the price is per, such as property), or empty for a flat price"
		}
	}
	if in.MinUnits != nil {
		p.MinUnits = *in.MinUnits
	}
	if in.MaxUnits != nil {
		p.MaxUnits = nil
		if *in.MaxUnits != 0 {
			n := *in.MaxUnits
			p.MaxUnits = &n
		}
	}
	if !p.PerUnit() {
		p.MinUnits, p.MaxUnits = 1, nil
	}
	switch {
	case p.MinUnits < 1 || p.MinUnits > MaxUnits:
		fields["min_units"] = "must be between 1 and 100000"
	case p.MaxUnits != nil && (*p.MaxUnits < p.MinUnits || *p.MaxUnits > MaxUnits):
		fields["max_units"] = "must be from min_units to 100000, or 0 for no upper limit"
	}
	if in.OfferEndsOn != nil {
		p.OfferEndsOn = nil
		if raw := strings.TrimSpace(*in.OfferEndsOn); raw != "" {
			day, err := time.Parse(PaymentDayLayout, raw)
			if err != nil {
				fields["offer_ends_on"] = "must be a date (YYYY-MM-DD), or empty for none"
			} else {
				p.OfferEndsOn = &day
			}
		}
	}
	// A LISTINGS plan priced per property limits the listings to the
	// quantity paid for; its own limit is the most a subscriber can buy.
	if p.Category == CategoryListings && p.PerUnit() {
		kept := []Feature{{Code: FeatureMaxActiveListings, Limit: p.MaxUnits}}
		for _, f := range p.Features {
			if f.Code != FeatureMaxActiveListings {
				kept = append(kept, f)
			}
		}
		p.Features = kept
	}
	if p.Category != CategoryListings {
		p.PackageCode = ""
	} else if _, limits := p.Limit(FeatureMaxActiveListings); limits && p.PackageCode == "" {
		p.PackageCode = packageCodeFor(*p)
	}
	if len(fields) > 0 {
		return &ValidationError{Fields: fields}
	}
	return nil
}

func planState(p Plan) map[string]any {
	return map[string]any{"name": p.Name, "status": p.Status, "subscriber_kind": p.SubscriberKind, "eligible_roles": p.EligibleRoles,
		"features": p.Features, "prices": p.Prices, "sort_order": p.SortOrder, "package_code": p.PackageCode, "code": p.Code,
		"category": p.Category, "unit_label": p.UnitLabel, "min_units": p.MinUnits, "max_units": p.MaxUnits, "offer_ends_on": offerDay(p.OfferEndsOn)}
}

func offerDay(t *time.Time) *string {
	if t == nil {
		return nil
	}
	day := t.Format(PaymentDayLayout)
	return &day
}

// Plans returns every plan (retired ones too when asked).
func (s *Service) Plans(ctx context.Context, includeRetired bool) ([]Plan, error) {
	return s.d.Store.Plans(ctx, includeRetired)
}

// Plan returns one plan.
func (s *Service) Plan(ctx context.Context, id uuid.UUID) (Plan, error) {
	return s.d.Store.Plan(ctx, id)
}

// CreatePlan creates an ACTIVE plan.
func (s *Service) CreatePlan(ctx context.Context, p *auth.Principal, in PlanInput) (Plan, error) {
	now := s.now()
	plan := Plan{ID: uuid.New(), Status: PlanActive, Features: []Feature{}, Benefits: []string{}, CreatedAt: now, UpdatedAt: now}
	if p != nil {
		by := p.UserID
		plan.CreatedBy = &by
	}
	if err := applyPlan(&plan, in, true); err != nil {
		return Plan{}, err
	}
	audit := adminaudit.New(p.UserID, p.Name, adminaudit.ActionPlanCreated, adminaudit.TargetPlan, plan.ID.String(), plan.Name, "", nil, planState(plan), now)
	if err := s.d.Store.CreatePlan(ctx, plan, audit); err != nil {
		return Plan{}, err
	}
	return s.d.Store.Plan(ctx, plan.ID)
}

// UpdatePlan changes an ACTIVE plan. Existing subscriptions keep the name,
// period and amount they were invoiced with.
func (s *Service) UpdatePlan(ctx context.Context, p *auth.Principal, id uuid.UUID, in PlanInput) (Plan, error) {
	now := s.now()
	return s.d.Store.ChangePlan(ctx, id, func(plan *Plan) (adminaudit.Event, error) {
		if plan.Status == PlanRetired {
			return adminaudit.Event{}, ErrPlanRetired
		}
		before := planState(*plan)
		if err := applyPlan(plan, in, false); err != nil {
			return adminaudit.Event{}, err
		}
		plan.UpdatedAt = now
		return adminaudit.New(p.UserID, p.Name, adminaudit.ActionPlanUpdated, adminaudit.TargetPlan, plan.ID.String(), plan.Name, "", before, planState(*plan), now), nil
	})
}

// RetirePlan retires a plan: it is no longer offered or renewed; the
// subscriptions already taken run to their end.
func (s *Service) RetirePlan(ctx context.Context, p *auth.Principal, id uuid.UUID) (Plan, error) {
	now := s.now()
	return s.d.Store.ChangePlan(ctx, id, func(plan *Plan) (adminaudit.Event, error) {
		if plan.Status == PlanRetired {
			return adminaudit.Event{}, ErrPlanRetired
		}
		plan.Status, plan.RetiredAt, plan.UpdatedAt = PlanRetired, &now, now
		return adminaudit.New(p.UserID, p.Name, adminaudit.ActionPlanRetired, adminaudit.TargetPlan, plan.ID.String(), plan.Name, "",
			map[string]any{"status": PlanActive}, map[string]any{"status": PlanRetired}, now), nil
	})
}

// ---------------------------------------------------------------------------
// The subscriber's side
// ---------------------------------------------------------------------------

// Subscriber is someone who can hold a subscription.
type Subscriber struct {
	Kind       string    `json:"kind"`
	ID         uuid.UUID `json:"id"`
	Name       string    `json:"name"`
	MarketCode string    `json:"market_code,omitempty"`
}

// subscribers are the caller and the organisations they own.
func subscribers(p *auth.Principal) []Subscriber {
	out := []Subscriber{{Kind: KindIndividual, ID: p.UserID, Name: p.Name}}
	for _, m := range p.Memberships {
		if m.Role == auth.RoleOwner {
			out = append(out, Subscriber{Kind: KindOrganisation, ID: m.OrganisationID, Name: m.OrganisationName, MarketCode: m.MarketCode})
		}
	}
	return out
}

func subscriberIDs(list []Subscriber) []uuid.UUID {
	ids := make([]uuid.UUID, 0, len(list))
	for _, x := range list {
		ids = append(ids, x.ID)
	}
	return ids
}

// eligible reports whether the caller holds an approved (ACTIVE) role the
// plan is offered to, and owns an organisation when the plan is for one.
func eligible(p *auth.Principal, plan Plan) bool {
	holds := false
	for _, r := range p.AccountRoles {
		if r.Status == identity.AccountRoleActive && slices.Contains(plan.EligibleRoles, r.Role) {
			holds = true
		}
	}
	if !holds {
		return false
	}
	if plan.SubscriberKind == KindOrganisation {
		return len(subscribers(p)) > 1
	}
	return true
}

// AvailablePlans returns the ACTIVE plans the caller may take. With a market,
// only the prices in its currency are kept (and a plan without one is left out).
func (s *Service) AvailablePlans(ctx context.Context, p *auth.Principal, market string) ([]Plan, string, error) {
	currency := ""
	if market != "" {
		cur, ok, err := s.d.Currency(ctx, strings.ToUpper(market))
		if err != nil {
			return nil, "", err
		}
		if !ok {
			return nil, "", &ValidationError{Fields: map[string]string{"market": "is not a known country code"}}
		}
		currency = cur
	}
	all, err := s.d.Store.Plans(ctx, false)
	if err != nil {
		return nil, "", err
	}
	out := []Plan{}
	now := s.now()
	for _, plan := range all {
		if !eligible(p, plan) || !plan.OfferOpen(now) {
			continue
		}
		if currency != "" {
			var kept []Price
			for _, pr := range plan.Prices {
				if pr.CurrencyCode == currency {
					kept = append(kept, pr)
				}
			}
			if len(kept) == 0 {
				continue
			}
			plan.Prices = kept
		}
		out = append(out, plan)
	}
	return out, currency, nil
}

// SubscriberState is one subscriber's subscriptions as GET /v1/me/subscriptions shows them.
type SubscriberState struct {
	Subscriber Subscriber
	Current    *Subscription
	Upcoming   *Subscription
	Pending    *Subscription
	History    []Subscription
	CanRenew   bool
	// ActiveListings is the subscriber's published listings now;
	// MaxActiveListings the current plan's limit (nil: unlimited or no plan).
	ActiveListings    int
	MaxActiveListings *int
	HasLimit          bool
	// PackageCode is the current plan's listing package ("": none).
	PackageCode string
	// Extras are the subscriber's subscriptions outside the LISTINGS plans
	// that wait for payment, run or start later (API 0.70.0).
	Extras []Subscription
}

func (s *Service) state(ctx context.Context, sub Subscriber, list []Subscription, now time.Time) (SubscriberState, error) {
	st := SubscriberState{Subscriber: sub, History: []Subscription{}, Extras: []Subscription{}}
	for i := range list {
		x := list[i]
		if x.SubscriberID != sub.ID || x.SubscriberKind != sub.Kind {
			continue
		}
		st.History = append(st.History, x)
		if x.Category != "" && x.Category != CategoryListings {
			if x.Status == StatusPendingPayment || x.EffectiveStatus(now) == StatusActive {
				st.Extras = append(st.Extras, x)
			}
			continue
		}
		switch {
		case x.Current(now) && st.Current == nil:
			st.Current = &list[i]
		case x.Upcoming(now) && st.Upcoming == nil:
			st.Upcoming = &list[i]
		case x.Status == StatusPendingPayment && st.Pending == nil:
			st.Pending = &list[i]
		}
	}
	if st.Current != nil {
		opens := st.Current.RenewalOpensAt()
		st.CanRenew = st.Pending == nil && st.Upcoming == nil && opens != nil && !now.Before(*opens)
		if plan, err := s.d.Store.Plan(ctx, st.Current.PlanID); err == nil {
			st.MaxActiveListings, st.HasLimit = plan.Limit(FeatureMaxActiveListings)
			st.PackageCode = plan.PackageCode
		} else if !errors.Is(err, ErrPlanNotFound) {
			return SubscriberState{}, err
		}
		if n, ok := st.Current.ListingLimit(); ok {
			st.MaxActiveListings, st.HasLimit = &n, true
		}
	}
	n, err := s.d.Store.ActiveListings(ctx, sub.Kind, sub.ID, now)
	if err != nil {
		return SubscriberState{}, err
	}
	st.ActiveListings = n
	return st, nil
}

// Mine returns the subscriptions of the caller and of the organisations
// they own.
func (s *Service) Mine(ctx context.Context, p *auth.Principal) ([]SubscriberState, error) {
	subs := subscribers(p)
	list, _, err := s.d.Store.Subscriptions(ctx, Filter{Subscribers: subscriberIDs(subs)})
	if err != nil {
		return nil, err
	}
	now := s.now()
	out := make([]SubscriberState, 0, len(subs))
	for _, sub := range subs {
		st, err := s.state(ctx, sub, list, now)
		if err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, nil
}

// RequestInput is the body of POST /v1/me/subscriptions.
type RequestInput struct {
	PlanID         string `json:"plan_id"`
	Period         string `json:"period"`
	MarketCode     string `json:"market_code"`
	OrganisationID string `json:"organisation_id"`
	// Quantity is how many units of a plan priced per unit (API 0.70.0);
	// omitted, it is the plan's minimum.
	Quantity int `json:"quantity"`
}

// resolveSubscriber decides who the subscription is for and its market.
func resolveSubscriber(p *auth.Principal, plan Plan, in RequestInput, fields map[string]string) (Subscriber, string) {
	market := strings.ToUpper(strings.TrimSpace(in.MarketCode))
	if plan.SubscriberKind == KindOrganisation || (plan.SubscriberKind == KindAny && strings.TrimSpace(in.OrganisationID) != "") {
		id, err := uuid.Parse(strings.TrimSpace(in.OrganisationID))
		if err != nil {
			fields["organisation_id"] = "is required for this plan (an organisation you own)"
			return Subscriber{}, ""
		}
		for _, sub := range subscribers(p) {
			if sub.Kind == KindOrganisation && sub.ID == id {
				if market != "" && market != sub.MarketCode {
					fields["market_code"] = "must be the organisation's country (" + sub.MarketCode + ")"
				}
				return sub, sub.MarketCode
			}
		}
		return Subscriber{ID: uuid.Nil}, ""
	}
	if strings.TrimSpace(in.OrganisationID) != "" {
		fields["organisation_id"] = "must be empty: this plan is for a person"
	}
	if market == "" && len(p.Memberships) > 0 {
		market = p.Memberships[0].MarketCode
	}
	if market == "" {
		fields["market_code"] = "is required (the country whose currency you will pay in)"
	}
	return Subscriber{Kind: KindIndividual, ID: p.UserID, Name: p.Name}, market
}

// Request asks for a plan: a PENDING_PAYMENT subscription with its invoice.
func (s *Service) Request(ctx context.Context, p *auth.Principal, in RequestInput) (Subscription, error) {
	fields := map[string]string{}
	planID, err := uuid.Parse(strings.TrimSpace(in.PlanID))
	if err != nil {
		fields["plan_id"] = "is required"
	}
	period := strings.ToUpper(strings.TrimSpace(in.Period))
	if !slices.Contains(Periods(), period) {
		fields["period"] = periodsMessage()
	}
	if len(fields) > 0 {
		return Subscription{}, &ValidationError{Fields: fields}
	}
	plan, err := s.d.Store.Plan(ctx, planID)
	if err != nil {
		return Subscription{}, err
	}
	plan.normalise()
	now := s.now()
	if plan.Status != PlanActive {
		return Subscription{}, ErrPlanNotAvailable
	}
	if !plan.OfferOpen(now) {
		return Subscription{}, ErrOfferEnded
	}
	quantity := in.Quantity
	if quantity == 0 {
		quantity = plan.MinUnits
	}
	if msg := plan.QuantityError(quantity); msg != "" {
		fields["quantity"] = msg
	}
	sub, market := resolveSubscriber(p, plan, in, fields)
	if len(fields) > 0 {
		return Subscription{}, &ValidationError{Fields: fields}
	}
	if sub.ID == uuid.Nil {
		return Subscription{}, ErrNotOwner
	}
	if !eligible(p, plan) {
		return Subscription{}, ErrNotEligible
	}
	currency, ok, err := s.d.Currency(ctx, market)
	if err != nil {
		return Subscription{}, err
	}
	if !ok {
		return Subscription{}, &ValidationError{Fields: map[string]string{"market_code": "is not a known country code"}}
	}
	price, err := s.chargeFor(ctx, plan, currency, period, sub.Kind, sub.ID, now)
	if err != nil {
		return Subscription{}, err
	}
	currency = price.Currency
	number, err := s.d.Store.NextInvoiceNumber(ctx, now.Year())
	if err != nil {
		return Subscription{}, err
	}
	requester := p.UserID
	x := Subscription{ID: uuid.New(), InvoiceNumber: number, PlanID: plan.ID, PlanName: plan.Name, Period: period, Status: StatusPendingPayment,
		SubscriberKind: sub.Kind, SubscriberID: sub.ID, SubscriberName: sub.Name, RequestedBy: &requester, RequestedByName: p.Name,
		MarketCode: market, CurrencyCode: currency, Amount: MulAmount(price.Amount, quantity), Quantity: quantity, UnitLabel: plan.UnitLabel,
		Category: plan.Category, Founding: price.Founding, CreatedAt: now, UpdatedAt: now}
	if sub.Kind == KindOrganisation {
		org := sub.ID
		x.OrganisationID = &org
	}
	ev := NewEvent(x.ID, ActionRequested, ActorSubscriber, p.UserID, p.Name, "", now)
	err = s.d.Store.CreateSubscription(ctx, x, ev, func(existing []Subscription) error { return conflict(existing, x, false, now) })
	if err != nil {
		return Subscription{}, err
	}
	return x, nil
}

// Owned returns a subscription of the caller (or of an organisation they
// own); ErrNotFound for anybody else's.
func (s *Service) Owned(ctx context.Context, p *auth.Principal, id uuid.UUID) (Subscription, error) {
	return s.own(ctx, p, id)
}

// own returns a subscription of the caller (or of an organisation they
// own); ErrNotFound for anybody else's.
func (s *Service) own(ctx context.Context, p *auth.Principal, id uuid.UUID) (Subscription, error) {
	x, err := s.d.Store.Subscription(ctx, id)
	if err != nil {
		return Subscription{}, err
	}
	for _, sub := range subscribers(p) {
		if sub.Kind == x.SubscriberKind && sub.ID == x.SubscriberID {
			return x, nil
		}
	}
	return Subscription{}, ErrNotFound
}

// Mine returns one of the caller's subscriptions with its history.
func (s *Service) MineOne(ctx context.Context, p *auth.Principal, id uuid.UUID) (Subscription, []Event, error) {
	x, err := s.own(ctx, p, id)
	if err != nil {
		return Subscription{}, nil, err
	}
	events, err := s.d.Store.Events(ctx, id)
	return x, events, err
}

// CancelPending withdraws the caller's request while it waits for payment.
func (s *Service) CancelPending(ctx context.Context, p *auth.Principal, id uuid.UUID) (Subscription, error) {
	if _, err := s.own(ctx, p, id); err != nil {
		return Subscription{}, err
	}
	now := s.now()
	return s.d.Store.ChangeSubscription(ctx, id, func(x *Subscription) (Change, error) {
		if x.Status != StatusPendingPayment {
			return Change{}, ErrState
		}
		x.Status, x.CancelledAt, x.CancelReason, x.CancelledBy, x.UpdatedAt = StatusCancelled, &now, "Cancelled by the subscriber.", ActorSubscriber, now
		return Change{Events: []Event{NewEvent(x.ID, ActionCancelled, ActorSubscriber, p.UserID, p.Name, "", now)}}, nil
	})
}

// RenewInput is the body of POST /v1/me/subscriptions/{id}/renew.
type RenewInput struct {
	// Period defaults to the current subscription's.
	Period string `json:"period"`
	// Quantity defaults to the current subscription's (API 0.70.0).
	Quantity int `json:"quantity"`
}

// Renew asks for the next period of a current subscription: from 30 days
// before its end, a new PENDING_PAYMENT subscription that will start when
// the current one ends.
func (s *Service) Renew(ctx context.Context, p *auth.Principal, id uuid.UUID, in RenewInput) (Subscription, error) {
	cur, err := s.own(ctx, p, id)
	if err != nil {
		return Subscription{}, err
	}
	now := s.now()
	period := strings.ToUpper(strings.TrimSpace(in.Period))
	if period == "" {
		period = cur.Period
	}
	if !slices.Contains(Periods(), period) {
		return Subscription{}, &ValidationError{Fields: map[string]string{"period": periodsMessage()}}
	}
	cur.normalise()
	if !cur.Current(now) {
		return Subscription{}, ErrState
	}
	if opens := cur.RenewalOpensAt(); opens == nil || now.Before(*opens) {
		return Subscription{}, ErrRenewalNotOpen
	}
	plan, err := s.d.Store.Plan(ctx, cur.PlanID)
	if err != nil {
		return Subscription{}, err
	}
	plan.normalise()
	if plan.Status != PlanActive {
		return Subscription{}, ErrPlanNotAvailable
	}
	if !plan.OfferOpen(now) {
		return Subscription{}, ErrOfferEnded
	}
	quantity := in.Quantity
	if quantity == 0 {
		quantity = cur.Quantity
	}
	if msg := plan.QuantityError(quantity); msg != "" {
		return Subscription{}, &ValidationError{Fields: map[string]string{"quantity": msg}}
	}
	price, err := s.chargeFor(ctx, plan, cur.CurrencyCode, period, cur.SubscriberKind, cur.SubscriberID, now)
	if err != nil {
		return Subscription{}, err
	}
	number, err := s.d.Store.NextInvoiceNumber(ctx, now.Year())
	if err != nil {
		return Subscription{}, err
	}
	requester, of := p.UserID, cur.ID
	x := Subscription{ID: uuid.New(), InvoiceNumber: number, PlanID: plan.ID, PlanName: plan.Name, Period: period, Status: StatusPendingPayment,
		SubscriberKind: cur.SubscriberKind, SubscriberID: cur.SubscriberID, SubscriberName: cur.SubscriberName, OrganisationID: cur.OrganisationID,
		RequestedBy: &requester, RequestedByName: p.Name, MarketCode: cur.MarketCode, CurrencyCode: price.Currency,
		Amount: MulAmount(price.Amount, quantity), Quantity: quantity, UnitLabel: plan.UnitLabel, Category: plan.Category, Founding: price.Founding,
		RenewalOf: &of, CreatedAt: now, UpdatedAt: now}
	ev := NewEvent(x.ID, ActionRenewalRequested, ActorSubscriber, p.UserID, p.Name, "Renewal of "+cur.InvoiceNumber, now)
	err = s.d.Store.CreateSubscription(ctx, x, ev, func(existing []Subscription) error { return conflict(existing, x, true, now) })
	if err != nil {
		return Subscription{}, err
	}
	return x, nil
}

// ---------------------------------------------------------------------------
// Administration
// ---------------------------------------------------------------------------

// List returns one page of subscriptions.
func (s *Service) List(ctx context.Context, f Filter) ([]Subscription, int, error) {
	fields := map[string]string{}
	if f.Status != "" && !slices.Contains(Statuses(), f.Status) {
		fields["status"] = "must be one of " + strings.Join(Statuses(), ", ")
	}
	if f.Period != "" && !slices.Contains(Periods(), f.Period) {
		fields["period"] = periodsMessage()
	}
	if f.SubscriberKind != "" && f.SubscriberKind != KindIndividual && f.SubscriberKind != KindOrganisation {
		fields["subscriber_kind"] = "must be INDIVIDUAL or ORGANISATION"
	}
	if f.Market != "" && len(f.Market) != 2 {
		fields["market"] = "must be a two-letter country code"
	}
	if len(fields) > 0 {
		return nil, 0, &ValidationError{Fields: fields}
	}
	return s.d.Store.Subscriptions(ctx, f)
}

// Detail is a subscription with its history and the subscriber's usage.
type Detail struct {
	Subscription      Subscription
	Events            []Event
	ActiveListings    int
	MaxActiveListings *int
	HasLimit          bool
	// PackageCode is the plan's listing package ("": none).
	PackageCode string
}

// Get returns a subscription's detail.
func (s *Service) Get(ctx context.Context, id uuid.UUID) (Detail, error) {
	x, err := s.d.Store.Subscription(ctx, id)
	if err != nil {
		return Detail{}, err
	}
	events, err := s.d.Store.Events(ctx, id)
	if err != nil {
		return Detail{}, err
	}
	d := Detail{Subscription: x, Events: events}
	if plan, err := s.d.Store.Plan(ctx, x.PlanID); err == nil {
		d.MaxActiveListings, d.HasLimit = plan.Limit(FeatureMaxActiveListings)
		d.PackageCode = plan.PackageCode
	}
	if n, ok := x.ListingLimit(); ok {
		d.MaxActiveListings, d.HasLimit = &n, true
	}
	if d.ActiveListings, err = s.d.Store.ActiveListings(ctx, x.SubscriberKind, x.SubscriberID, s.now()); err != nil {
		return Detail{}, err
	}
	return d, nil
}

// ApproveInput is the payment an administrator records.
type ApproveInput struct {
	PaymentReference string `json:"payment_reference"`
	Amount           string `json:"amount"`
	ReceivedOn       string `json:"received_on"`
	Note             string `json:"note"`
}

// Approve records the payment of a PENDING_PAYMENT subscription and
// activates it: it starts now, or when the subscriber's paid period ends for
// a renewal, and ends 3 months or a year later.
func (s *Service) Approve(ctx context.Context, p *auth.Principal, id uuid.UUID, in ApproveInput) (Detail, error) {
	fields := map[string]string{}
	ref := strings.TrimSpace(in.PaymentReference)
	if ref == "" || len(ref) > MaxReferenceLen {
		fields["payment_reference"] = "is required (the bank reference or receipt number, at most 100 characters)"
	}
	amount, ok := ParseAmount(in.Amount)
	if !ok {
		fields["amount"] = "must be a positive number with at most two decimals, as a string"
	}
	now := s.now()
	received, err := time.Parse(PaymentDayLayout, strings.TrimSpace(in.ReceivedOn))
	switch {
	case err != nil:
		fields["received_on"] = "must be a date (YYYY-MM-DD)"
	case received.After(now):
		fields["received_on"] = "cannot be in the future"
	}
	note := strings.TrimSpace(in.Note)
	if runes(note) > MaxNoteRunes {
		fields["note"] = "must be at most 1000 characters"
	}
	if len(fields) > 0 {
		return Detail{}, &ValidationError{Fields: fields}
	}
	by := recorder{kind: RecordedByAdmin, actorType: ActorAdmin, userID: p.UserID, name: p.Name}
	pay := Payment{Reference: ref, Amount: amount, ReceivedOn: received.Format(PaymentDayLayout), Note: note}
	return s.activate(ctx, id, by, pay, func(x *Subscription) error {
		if CompareAmounts(amount, x.Amount) < 0 {
			return ErrPaymentTooLow
		}
		return nil
	})
}

// recorder is who records a payment: an administrator, or the gateway.
type recorder struct {
	kind, actorType string
	userID          uuid.UUID
	name, provider  string
}

// GatewayName is how the payment gateway is named as an actor.
func GatewayName(provider string) string { return "Payment gateway (" + provider + ")" }

// activate records the payment of a PENDING_PAYMENT subscription and
// activates it: the one path of the administrator's approval and of the
// payment gateway. It starts now, or when the subscriber's paid period ends
// for a renewal, and ends 3 months or a year later; the plan's listing
// package is granted for that period (Change.Entitlement), with the history,
// the SUBSCRIPTION_APPROVED audit record and the SUBSCRIPTION_ACTIVATED email
// in the same transaction. check vets the payment against the subscription
// under its lock.
func (s *Service) activate(ctx context.Context, id uuid.UUID, by recorder, pay Payment, check func(x *Subscription) error) (Detail, error) {
	now := s.now()
	cur, err := s.d.Store.Subscription(ctx, id)
	if err != nil {
		return Detail{}, err
	}
	// A paid period of the same subscriber that ends later pushes the start.
	others, _, err := s.d.Store.Subscriptions(ctx, Filter{SubscriberKind: cur.SubscriberKind, Subscribers: []uuid.UUID{cur.SubscriberID}, Status: StatusActive})
	if err != nil {
		return Detail{}, err
	}
	cur.normalise()
	start := now
	for _, o := range others {
		// Only a period of the same holding pushes the start, and only where
		// one is held at a time (a check or an add-on starts at once).
		if !heldOnce(cur.Category) || !sameHolding(o, cur) {
			continue
		}
		if o.ID != cur.ID && o.EndsAt != nil && o.EndsAt.After(start) {
			start = *o.EndsAt
		}
	}
	packageCode := ""
	var mirror *PlanMirror
	if plan, err := s.d.Store.Plan(ctx, cur.PlanID); err == nil {
		packageCode = plan.PackageCode
		if m, ok := MirrorOf(plan); ok {
			mirror = &m
		}
	} else if !errors.Is(err, ErrPlanNotFound) {
		return Detail{}, err
	}
	founding, err := s.d.Store.Founding(ctx, cur.SubscriberKind, cur.SubscriberID)
	if err != nil {
		return Detail{}, err
	}
	if by.userID != uuid.Nil {
		u := by.userID
		pay.RecordedBy = &u
	}
	pay.RecordedByName, pay.RecordedByKind, pay.Provider = by.name, by.kind, by.provider
	if _, err := s.d.Store.ChangeSubscription(ctx, id, func(x *Subscription) (Change, error) {
		if x.Status != StatusPendingPayment {
			return Change{}, ErrState
		}
		if check != nil {
			if err := check(x); err != nil {
				return Change{}, err
			}
		}
		end := End(x.Period, start)
		x.Status, x.StartsAt, x.EndsAt, x.ActivatedAt, x.UpdatedAt = StatusActive, &start, &end, &now, now
		recorded := pay
		x.Payment = &recorded
		paid := fmt.Sprintf("%s %s received on %s, reference %s", x.CurrencyCode, pay.Amount, pay.ReceivedOn, pay.Reference)
		after := map[string]any{"status": StatusActive, "payment_amount": pay.Amount, "currency_code": x.CurrencyCode,
			"payment_reference": pay.Reference, "received_on": pay.ReceivedOn, "starts_at": start, "ends_at": end, "recorded_by": by.kind}
		if by.provider != "" {
			after["provider"] = by.provider
		}
		audit := adminaudit.New(by.userID, by.name, adminaudit.ActionSubscriptionApproved, adminaudit.TargetSubscription, x.ID.String(), x.InvoiceNumber,
			pay.Note, map[string]any{"status": StatusPendingPayment}, after, now)
		ch := Change{Events: []Event{
			NewEvent(x.ID, ActionPaymentRecorded, by.actorType, by.userID, by.name, paid, now),
			NewEvent(x.ID, ActionActivated, by.actorType, by.userID, by.name, "", now),
		}, Audit: &audit, Outbox: EventActivated}
		if packageCode != "" && cur.Category == CategoryListings {
			ch.Entitlement = &Entitlement{Grant: true, PackageCode: packageCode, Mirror: mirror}
			if n, ok := x.ListingLimit(); ok {
				ch.Entitlement.ListingLimit = &n
			}
		}
		// A founding invoice paid: the subscriber takes a place (kept if they hold one).
		if x.Founding && !founding.Member {
			until := foundingLock(founding.Offer, now)
			ch.ClaimFounding = &until
		}
		return ch, nil
	}); err != nil {
		return Detail{}, err
	}
	return s.Get(ctx, id)
}

// GatewayPayment is a payment the payment gateway confirmed (a verified
// webhook, or reconciliation with the provider).
type GatewayPayment struct {
	Provider string
	// Reference is the provider's payment reference (else its checkout's).
	Reference string
	Amount    string
	Currency  string
	PaidAt    time.Time
}

// ActivatePaid activates a PENDING_PAYMENT subscription the gateway was paid
// for, through the same path as Approve. The amount and currency must equal
// the invoice's (ErrPaymentMismatch); anything but PENDING_PAYMENT is
// ErrState.
func (s *Service) ActivatePaid(ctx context.Context, id uuid.UUID, gp GatewayPayment) (Detail, error) {
	amount, ok := ParseAmount(gp.Amount)
	ref := strings.TrimSpace(gp.Reference)
	if !ok || ref == "" || len(ref) > MaxReferenceLen || gp.Provider == "" {
		return Detail{}, ErrPaymentMismatch
	}
	paidAt := gp.PaidAt
	if paidAt.IsZero() {
		paidAt = s.now()
	}
	by := recorder{kind: RecordedByGateway, actorType: ActorGateway, name: GatewayName(gp.Provider), provider: gp.Provider}
	pay := Payment{Reference: ref, Amount: amount, ReceivedOn: paidAt.UTC().Format(PaymentDayLayout), Note: "Paid online (" + gp.Provider + ")."}
	return s.activate(ctx, id, by, pay, func(x *Subscription) error {
		if x.CurrencyCode != gp.Currency || CompareAmounts(amount, x.Amount) != 0 {
			return ErrPaymentMismatch
		}
		return nil
	})
}

// RefundRecord is money returned through the payment gateway.
type RefundRecord struct {
	// Full is true when the payment is now refunded in full.
	Full     bool
	Amount   string
	Currency string
	Reason   string
	// PaymentReference is the refunded payment's reference: a full refund
	// cancels the subscription only when that payment activated it.
	PaymentReference string
	// ActorType is ActorAdmin (an administrator's refund) or ActorGateway
	// (a refund made at the provider, reported by its webhook).
	ActorType string
	ActorID   uuid.UUID
	ActorName string
}

func clip(s string, n int) string {
	if runes(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// RecordRefund writes a refund into the subscription's history. A full
// refund of the payment that activated an ACTIVE (current or upcoming)
// subscription cancels it at once: access ends now, starts_at and ends_at
// keep the paid period for the record, refund_due is false (the money is
// back), the listing package it granted ends, and the subscriber is emailed
// as for any cancellation. A partial refund changes nothing else: the
// subscription runs to its end.
func (s *Service) RecordRefund(ctx context.Context, id uuid.UUID, r RefundRecord) (Subscription, error) {
	now := s.now()
	return s.d.Store.ChangeSubscription(ctx, id, func(x *Subscription) (Change, error) {
		note := clip(fmt.Sprintf("%s %s refunded through the payment gateway: %s", r.Currency, r.Amount, r.Reason), MaxNoteRunes)
		ch := Change{Events: []Event{NewEvent(x.ID, ActionRefunded, r.ActorType, r.ActorID, r.ActorName, note, now)}}
		from := x.EffectiveStatus(now)
		if r.Full && from == StatusActive && x.Payment != nil && x.Payment.Reference == r.PaymentReference {
			by := ActorSystem
			if r.ActorType == ActorAdmin {
				by = ActorAdmin
			}
			x.Status, x.CancelledAt, x.CancelledBy = StatusCancelled, &now, by
			x.CancelReason = clip("Refunded in full: "+r.Reason, MaxReasonRunes)
			x.RefundDue, x.RefundNote = false, note
			audit := adminaudit.New(r.ActorID, r.ActorName, adminaudit.ActionSubscriptionCanceled, adminaudit.TargetSubscription, x.ID.String(),
				x.InvoiceNumber, x.CancelReason, map[string]any{"status": from},
				map[string]any{"status": StatusCancelled, "refund_due": false, "refunded": r.Amount, "currency_code": r.Currency}, now)
			ch.Events = append(ch.Events, NewEvent(x.ID, ActionCancelled, r.ActorType, r.ActorID, r.ActorName, x.CancelReason, now))
			ch.Audit, ch.Outbox, ch.Entitlement = &audit, EventCancelled, &Entitlement{}
		}
		x.UpdatedAt = now
		return ch, nil
	})
}

// DecisionInput is the body of reject and of the administrator's cancel.
type DecisionInput struct {
	Reason     string `json:"reason"`
	RefundDue  bool   `json:"refund_due"`
	RefundNote string `json:"refund_note"`
}

func (in DecisionInput) validate() (reason, refundNote string, err error) {
	fields := map[string]string{}
	reason = strings.TrimSpace(in.Reason)
	if runes(reason) < 3 || runes(reason) > MaxReasonRunes {
		fields["reason"] = "is required (3 to 1000 characters)"
	}
	refundNote = strings.TrimSpace(in.RefundNote)
	if runes(refundNote) > MaxNoteRunes {
		fields["refund_note"] = "must be at most 1000 characters"
	}
	if len(fields) > 0 {
		return "", "", &ValidationError{Fields: fields}
	}
	return reason, refundNote, nil
}

// Reject refuses a PENDING_PAYMENT subscription. When a payment was received
// all the same, refund_due records that it must be returned (Refund Policy:
// "Service not activated").
func (s *Service) Reject(ctx context.Context, p *auth.Principal, id uuid.UUID, in DecisionInput) (Detail, error) {
	reason, refundNote, err := in.validate()
	if err != nil {
		return Detail{}, err
	}
	now := s.now()
	if _, err := s.d.Store.ChangeSubscription(ctx, id, func(x *Subscription) (Change, error) {
		if x.Status != StatusPendingPayment {
			return Change{}, ErrState
		}
		x.Status, x.RejectedAt, x.RejectionReason, x.RefundDue, x.RefundNote, x.UpdatedAt = StatusRejected, &now, reason, in.RefundDue, refundNote, now
		audit := adminaudit.New(p.UserID, p.Name, adminaudit.ActionSubscriptionRejected, adminaudit.TargetSubscription, x.ID.String(), x.InvoiceNumber, reason,
			map[string]any{"status": StatusPendingPayment}, map[string]any{"status": StatusRejected, "refund_due": in.RefundDue}, now)
		return Change{Events: []Event{NewEvent(x.ID, ActionRejected, ActorAdmin, p.UserID, p.Name, reason, now)}, Audit: &audit, Outbox: EventRejected}, nil
	}); err != nil {
		return Detail{}, err
	}
	return s.Get(ctx, id)
}

// Cancel ends an ACTIVE (current or upcoming) or PENDING_PAYMENT
// subscription on an administrator's decision. refund_due records whether
// the unused part is to be refunded under the Refund Policy (for example a
// withdrawal that is not for the subscriber's breach of the terms); no money
// moves here.
func (s *Service) Cancel(ctx context.Context, p *auth.Principal, id uuid.UUID, in DecisionInput) (Detail, error) {
	reason, refundNote, err := in.validate()
	if err != nil {
		return Detail{}, err
	}
	now := s.now()
	if _, err := s.d.Store.ChangeSubscription(ctx, id, func(x *Subscription) (Change, error) {
		from := x.EffectiveStatus(now)
		if from != StatusActive && from != StatusPendingPayment {
			return Change{}, ErrState
		}
		x.Status, x.CancelledAt, x.CancelReason, x.CancelledBy, x.UpdatedAt = StatusCancelled, &now, reason, ActorAdmin, now
		x.RefundDue, x.RefundNote = in.RefundDue, refundNote
		audit := adminaudit.New(p.UserID, p.Name, adminaudit.ActionSubscriptionCanceled, adminaudit.TargetSubscription, x.ID.String(), x.InvoiceNumber, reason,
			map[string]any{"status": from}, map[string]any{"status": StatusCancelled, "refund_due": in.RefundDue, "refund_note": refundNote}, now)
		ch := Change{Events: []Event{NewEvent(x.ID, ActionCancelled, ActorAdmin, p.UserID, p.Name, reason, now)}, Audit: &audit, Outbox: EventCancelled}
		if from == StatusActive {
			// The listing package it granted ends with it.
			ch.Entitlement = &Entitlement{}
		}
		return ch, nil
	}); err != nil {
		return Detail{}, err
	}
	return s.Get(ctx, id)
}

// RemindEnding sends the one "ends soon" reminder to every ACTIVE
// subscription that ends within days and has no renewal (API 0.75.0).
func (s *Service) RemindEnding(ctx context.Context, days int) (int, error) {
	if days <= 0 {
		return 0, nil
	}
	now := s.now()
	told, err := s.d.Store.NotifyEnding(ctx, now, now.AddDate(0, 0, days))
	return len(told), err
}

// Sweep records the expiry of every ACTIVE subscription whose end has passed.
func (s *Service) Sweep(ctx context.Context) (int, error) {
	expired, err := s.d.Store.ExpireDue(ctx, s.now())
	return len(expired), err
}
