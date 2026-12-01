package subscriptions

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"rightproperty365.com/backend/internal/platform/adminaudit"
)

// foundingContract is what every Store must do for the founding offer. The
// Postgres database is shared, so places are counted from what is there.
func foundingContract(t *testing.T, s Store) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	base, err := s.Founding(ctx, "", uuid.Nil)
	if err != nil {
		t.Fatal(err)
	}
	// Two places left from here.
	if err := s.SetFoundingOffer(ctx, FoundingOffer{Enabled: true, Places: base.Taken + 2, LockMonths: 12}, nil, now); err != nil {
		t.Fatal(err)
	}
	st, err := s.Founding(ctx, "", uuid.Nil)
	if err != nil || !st.Offer.Enabled || st.PlacesLeft() != 2 || st.Offer.LockMonths != 12 {
		t.Fatalf("offer: %+v %v", st, err)
	}

	ten := 10
	plan := Plan{ID: uuid.New(), Name: "Founding contract " + uuid.NewString()[:8], SubscriberKind: KindOrganisation, EligibleRoles: []string{"ESTATE_AGENT"},
		Features: []Feature{{Code: FeatureMaxActiveListings, Limit: &ten}}, Benefits: []string{},
		Prices: []Price{{CurrencyCode: "USD", Period: PeriodQuarterly, Amount: "249.00", FoundingAmount: "199.00"}, {CurrencyCode: "USD", Period: PeriodYearly, Amount: "900.00"}},
		Status: PlanActive, CreatedAt: now, UpdatedAt: now}
	audit := adminaudit.New(uuid.Nil, "Test", adminaudit.ActionPlanCreated, adminaudit.TargetPlan, plan.ID.String(), plan.Name, "", nil, nil, now)
	if err := s.CreatePlan(ctx, plan, audit); err != nil {
		t.Fatal(err)
	}
	got, err := s.Plan(ctx, plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	quarterly, _ := got.PriceFor("USD", PeriodQuarterly)
	yearly, _ := got.PriceFor("USD", PeriodYearly)
	if quarterly.FoundingAmount != "199.00" || yearly.FoundingAmount != "" {
		t.Fatalf("founding prices are kept beside the standard ones: %+v %+v", quarterly, yearly)
	}

	// A founding invoice that waits for payment holds a place.
	first := uuid.New()
	number, err := s.NextInvoiceNumber(ctx, 2026)
	if err != nil {
		t.Fatal(err)
	}
	x := Subscription{ID: uuid.New(), InvoiceNumber: number, PlanID: plan.ID, PlanName: plan.Name, Period: PeriodQuarterly, Status: StatusPendingPayment,
		SubscriberKind: KindOrganisation, SubscriberID: first, SubscriberName: "First", MarketCode: "ZW", CurrencyCode: "USD", Amount: "199.00",
		Founding: true, CreatedAt: now, UpdatedAt: now}
	if err := s.CreateSubscription(ctx, x, NewEvent(x.ID, ActionRequested, ActorSubscriber, uuid.Nil, "First", "", now), nil); err != nil {
		t.Fatal(err)
	}
	stored, err := s.Subscription(ctx, x.ID)
	if err != nil || !stored.Founding {
		t.Fatalf("the subscription remembers its founding price: %+v %v", stored, err)
	}
	if st, _ = s.Founding(ctx, KindOrganisation, first); st.PlacesLeft() != 1 || st.Member {
		t.Fatalf("a waiting founding invoice takes a place but is not yet a member: %+v", st)
	}

	// Paid: the subscriber becomes a member, and the place is counted once.
	until := now.AddDate(0, 12, 0)
	if _, err := s.ChangeSubscription(ctx, x.ID, func(sub *Subscription) (Change, error) {
		start, end := now, now.AddDate(0, 3, 0)
		sub.Status, sub.StartsAt, sub.EndsAt, sub.ActivatedAt, sub.UpdatedAt = StatusActive, &start, &end, &now, now
		sub.Payment = &Payment{Reference: "T-1", Amount: "199.00", ReceivedOn: now.Format(PaymentDayLayout), RecordedByKind: RecordedByAdmin}
		return Change{ClaimFounding: &until}, nil
	}); err != nil {
		t.Fatal(err)
	}
	st, err = s.Founding(ctx, KindOrganisation, first)
	if err != nil || !st.Member || !st.LockedUntil.Equal(until) || st.PlacesLeft() != 1 {
		t.Fatalf("member: %+v %v", st, err)
	}
	if !st.Applies(now.AddDate(0, 11, 0)) || st.Applies(until) {
		t.Fatal("a member keeps the founding price until the lock ends, and not after")
	}
	// A second claim never moves the lock.
	later := until.AddDate(1, 0, 0)
	if _, err := s.ChangeSubscription(ctx, x.ID, func(sub *Subscription) (Change, error) {
		sub.UpdatedAt = now
		return Change{ClaimFounding: &later}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if st, _ = s.Founding(ctx, KindOrganisation, first); !st.LockedUntil.Equal(until) {
		t.Fatalf("the lock is set once: %v", st.LockedUntil)
	}

	// Somebody else still gets a place; with none left, nobody new does.
	other := uuid.New()
	if st, _ = s.Founding(ctx, KindOrganisation, other); st.Member || !st.Applies(now) {
		t.Fatalf("a place is left for the next subscriber: %+v", st)
	}
	if err := s.SetFoundingOffer(ctx, FoundingOffer{Enabled: true, Places: st.Taken, LockMonths: 12}, nil, now); err != nil {
		t.Fatal(err)
	}
	if st, _ = s.Founding(ctx, KindOrganisation, other); st.Applies(now) {
		t.Fatal("no places left: a new subscriber pays the standard price")
	}
	if st, _ = s.Founding(ctx, KindOrganisation, first); !st.Applies(now) {
		t.Fatal("a member keeps the founding price when the places run out")
	}
	// Switched off: no new places, members unaffected.
	if err := s.SetFoundingOffer(ctx, FoundingOffer{Enabled: false, Places: 1000, LockMonths: 12}, nil, now); err != nil {
		t.Fatal(err)
	}
	if st, _ = s.Founding(ctx, KindOrganisation, other); st.Applies(now) || st.PlacesLeft() != 0 {
		t.Fatal("the offer is off")
	}
	if st, _ = s.Founding(ctx, KindOrganisation, first); !st.Applies(now) {
		t.Fatal("a member keeps the founding price when the offer is switched off")
	}
}

func TestFoundingMemoryStore(t *testing.T) { foundingContract(t, NewMemoryStore(nil)) }

func TestFoundingPostgresStore(t *testing.T) {
	foundingContract(t, NewPostgresStore(openTestDatabase(t)))
}

func TestChargeFor(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	store := NewMemoryStore(nil)
	svc := NewService(Deps{Store: store, Now: func() time.Time { return now }})
	plan := Plan{ID: uuid.New(), Name: "Agency 10", Prices: []Price{
		{CurrencyCode: "USD", Period: PeriodQuarterly, Amount: "249.00", FoundingAmount: "199.00"},
		{CurrencyCode: "GBP", Period: PeriodQuarterly, Amount: "200.00"},
	}}
	org := uuid.New()

	// The offer is off by default: the standard price.
	c, err := svc.chargeFor(ctx, plan, "USD", PeriodQuarterly, KindOrganisation, org, now)
	if err != nil || c.Amount != "249.00" || c.Currency != "USD" || c.Founding {
		t.Fatalf("standard: %+v %v", c, err)
	}
	if err := store.SetFoundingOffer(ctx, FoundingOffer{Enabled: true, Places: 100, LockMonths: 12}, nil, now); err != nil {
		t.Fatal(err)
	}
	if c, _ = svc.chargeFor(ctx, plan, "USD", PeriodQuarterly, KindOrganisation, org, now); c.Amount != "199.00" || !c.Founding {
		t.Fatalf("founding: %+v", c)
	}
	// A price in the country's own currency wins; it has no founding price.
	if c, _ = svc.chargeFor(ctx, plan, "GBP", PeriodQuarterly, KindOrganisation, org, now); c.Amount != "200.00" || c.Currency != "GBP" || c.Founding {
		t.Fatalf("own currency: %+v", c)
	}
	// No price in the country's currency: the US dollar price, invoiced in US dollars.
	if c, _ = svc.chargeFor(ctx, plan, "MUR", PeriodQuarterly, KindOrganisation, org, now); c.Amount != "199.00" || c.Currency != FallbackCurrency {
		t.Fatalf("fallback: %+v", c)
	}
	if _, err := svc.chargeFor(ctx, plan, "MUR", PeriodYearly, KindOrganisation, org, now); !errors.Is(err, ErrPriceMissing) {
		t.Fatalf("no price for the period anywhere: %v", err)
	}
}

func TestPlanValidationOfPricingPackages(t *testing.T) {
	name, kind := "Agency 10", KindOrganisation
	roles := ProfessionalRoles()[:1]
	ten := 10
	features := []Feature{{Code: FeatureMaxActiveListings, Limit: &ten}}
	prices := []Price{{CurrencyCode: "usd", Period: "quarterly", Amount: "249", FoundingAmount: "199"}}
	p := Plan{ID: uuid.New()}
	if err := applyPlan(&p, PlanInput{Name: &name, SubscriberKind: &kind, EligibleRoles: &roles, Features: &features, Prices: &prices}, true); err != nil {
		t.Fatal(err)
	}
	if p.PackageCode != "AGENCY_10" {
		t.Fatalf("a plan with a listing limit gets its package code from its name: %q", p.PackageCode)
	}
	if p.Prices[0].Amount != "249.00" || p.Prices[0].FoundingAmount != "199.00" {
		t.Fatalf("prices: %+v", p.Prices)
	}
	m, ok := MirrorOf(p)
	if !ok || m.Code != "AGENCY_10" || m.Limit == nil || *m.Limit != 10 {
		t.Fatalf("mirror: %+v %v", m, ok)
	}

	// The founding price must be below the price.
	bad := []Price{{CurrencyCode: "USD", Period: PeriodQuarterly, Amount: "249", FoundingAmount: "249"}}
	var verr *ValidationError
	if err := applyPlan(&p, PlanInput{Prices: &bad}, false); !errors.As(err, &verr) || verr.Fields["prices"] == "" {
		t.Fatalf("a founding price at the price is refused: %v", err)
	}

	// Unlimited is a listing limit too: a nil limit, mirrored as unlimited.
	unlimited := []Feature{{Code: FeatureMaxActiveListings}}
	u := Plan{ID: uuid.New()}
	uname := "Unlimited"
	if err := applyPlan(&u, PlanInput{Name: &uname, SubscriberKind: &kind, EligibleRoles: &roles, Features: &unlimited, Prices: &prices}, true); err != nil {
		t.Fatal(err)
	}
	if m, ok := MirrorOf(u); !ok || m.Limit != nil || m.Code != "UNLIMITED" {
		t.Fatalf("unlimited mirror: %+v %v", m, ok)
	}

	// A plan with no listing limit grants no package.
	none := Plan{ID: uuid.New()}
	empty := []Feature{}
	if err := applyPlan(&none, PlanInput{Name: &name, SubscriberKind: &kind, EligibleRoles: &roles, Features: &empty, Prices: &prices}, true); err != nil {
		t.Fatal(err)
	}
	if _, ok := MirrorOf(none); ok || none.PackageCode != "" {
		t.Fatalf("no limit, no package: %+v", none)
	}

	// A name that gives no code falls back to the plan's id.
	odd := Plan{ID: uuid.New(), Name: "10"}
	if code := packageCodeFor(odd); !packageCodeRe.MatchString(code) {
		t.Fatalf("code for an odd name: %q", code)
	}
}
