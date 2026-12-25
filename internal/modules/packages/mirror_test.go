package packages

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestCheckLimit(t *testing.T) {
	org := Account{Kind: KindOrganisation, ID: uuid.New()}
	owner := Account{Kind: KindDirectOwner, ID: uuid.New()}
	limited := Resolved{Basis: BasisAssigned, Package: &Package{Name: "Agency 10", Code: "AGENCY_10", ListingLimit: 10}}
	unlimited := Resolved{Basis: BasisAssigned, Package: &Package{Name: "Unlimited", Code: "UNLIMITED", Unlimited: true}}
	none := Resolved{Basis: BasisNone}

	if err := CheckLimit(limited, 9, org, "ZW"); err != nil {
		t.Fatalf("room for one more: %v", err)
	}
	var quota *QuotaError
	if err := CheckLimit(limited, 10, org, "ZW"); !errors.As(err, &quota) || quota.Limit != 10 || quota.Used != 10 {
		t.Fatalf("at the limit: %v", err)
	}
	if err := CheckLimit(unlimited, 5000, org, "ZW"); err != nil {
		t.Fatalf("an unlimited package never refuses: %v", err)
	}

	// Without the rule, no package means no limit, as before.
	if RequirePackage() {
		t.Fatal("the rule is off unless it is switched on")
	}
	if err := CheckLimit(none, 100, org, "ZW"); err != nil {
		t.Fatalf("no package, rule off: %v", err)
	}
	// With it, an organisation needs a package; a direct owner does not.
	SetRequirePackage(true)
	t.Cleanup(func() { SetRequirePackage(false) })
	var missing *NoPackageError
	if err := CheckLimit(none, 0, org, "ZW"); !errors.As(err, &missing) || missing.MarketCode != "ZW" || missing.Account != org {
		t.Fatalf("an organisation with no package cannot go live: %v", err)
	}
	if err := CheckLimit(none, 0, owner, "ZW"); err != nil {
		t.Fatalf("a direct owner is not affected: %v", err)
	}
	if err := CheckLimit(limited, 3, org, "ZW"); err != nil {
		t.Fatalf("an organisation with a package goes live: %v", err)
	}
}

func TestMirroredPackage(t *testing.T) {
	now := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	s := NewMemoryStore(nil)
	org := Account{Kind: KindOrganisation, ID: uuid.New()}
	ten := 10
	m := Mirror{PlanID: uuid.New(), Code: "AGENCY_10", Name: "Agency 10", Description: "Ten live listings", Limit: &ten, Active: true, Sort: 1}

	// A paid subscription in a country that has no package yet makes it from the plan.
	grant := InvoiceGrant{Account: org, MarketCode: "ZW", PackageCode: m.Code, StartsOn: now, EndsOn: now.AddDate(0, 3, 0), SubscriptionID: uuid.New(),
		Label: "Subscription RPS-2026-000001", At: now, Mirror: &m}
	if !s.GrantInvoice(grant) {
		t.Fatal("the grant is made")
	}
	r := s.ResolveNow(org, "ZW", now)
	if r.Package == nil || r.Package.Code != "AGENCY_10" || r.Package.ListingLimit != 10 || r.Package.Unlimited || r.Package.PlanID == nil || *r.Package.PlanID != m.PlanID {
		t.Fatalf("the country's package mirrors the plan: %+v", r.Package)
	}
	if r.Package.Default {
		t.Fatal("a mirrored package is never a country's default")
	}

	// The plan changes: so does every package that mirrors it.
	m.Name, m.Limit = "Agency Unlimited", nil
	s.MirrorPlan(m, now.Add(time.Hour))
	r = s.ResolveNow(org, "ZW", now)
	if r.Package.Name != "Agency Unlimited" || !r.Package.Unlimited {
		t.Fatalf("after the plan changed: %+v", r.Package)
	}
	if err := CheckLimit(r, 500, org, "ZW"); err != nil {
		t.Fatalf("unlimited now: %v", err)
	}
	if u := usageOf(MarketView{Code: "ZW", Name: "Zimbabwe"}, r, []time.Time{now.AddDate(0, 1, 0)}); u.Limit != nil || u.AtLimit || u.Message == "" {
		t.Fatalf("the usage of an unlimited package has no limit: %+v", u)
	}

	// A plan that is no longer offered grants nothing in a new country.
	m.Active = false
	other := grant
	other.MarketCode, other.SubscriptionID, other.Mirror = "GB", uuid.New(), &m
	if s.GrantInvoice(other) {
		t.Fatal("a retired plan makes no package")
	}
}
