package packages

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// The mirror on Postgres: the grant makes the country's package from the
// plan, a change to the plan reaches it, an unlimited package never refuses,
// and with the rule on an organisation with no package cannot go live.
func TestMirroredPackagePostgres(t *testing.T) {
	pool := openTestDatabase(t)
	ctx := context.Background()
	fx := seedRows(t, pool)
	now := time.Now().UTC().Truncate(time.Microsecond)
	store := NewPostgresStore(pool)
	org := Account{Kind: KindOrganisation, ID: fx.org}
	owner := Account{Kind: KindDirectOwner, ID: fx.owner}
	sub := insertSubscription(t, pool, fx.org, now)
	var planID uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT plan_id FROM subscriptions WHERE id = $1`, sub).Scan(&planID); err != nil {
		t.Fatal(err)
	}
	inTx := func(fn func(tx pgx.Tx) error) error {
		t.Helper()
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if err := fn(tx); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	enforce := func(acct Account) error {
		return inTx(func(tx pgx.Tx) error { return EnforceTx(ctx, tx, acct, "ZW", uuid.New(), now) })
	}

	// The database is shared with the other tests, which leave a default package in ZW: without
	// one, an account with no assignment has no package, which is what this test is about.
	if _, err := pool.Exec(ctx, `UPDATE listing_packages SET is_default = false WHERE market_code = 'ZW' AND is_default`); err != nil {
		t.Fatal(err)
	}
	// Rule off: an organisation with no package is not limited, as before.
	if err := enforce(org); err != nil {
		t.Fatalf("no package, rule off: %v", err)
	}
	SetRequirePackage(true)
	t.Cleanup(func() { SetRequirePackage(false) })
	var missing *NoPackageError
	if err := enforce(org); !errors.As(err, &missing) || missing.MarketCode != "ZW" {
		t.Fatalf("an organisation with no package cannot go live: %v", err)
	}
	if err := enforce(owner); err != nil {
		t.Fatalf("a direct owner is not affected: %v", err)
	}

	// The subscription is paid: the country's package is made from the plan.
	one := 1
	m := Mirror{PlanID: planID, Code: "MIRROR_" + fx.suffix, Name: "Agency One", Description: "One live listing", Limit: &one, Active: true, Sort: 3}
	grant := InvoiceGrant{Account: org, MarketCode: "ZW", PackageCode: m.Code, StartsOn: now, EndsOn: now.AddDate(0, 3, 0), SubscriptionID: sub,
		Label: "Subscription RPS-T", At: now, Mirror: &m}
	var granted bool
	if err := inTx(func(tx pgx.Tx) (err error) { granted, err = GrantInvoiceTx(ctx, tx, grant); return }); err != nil || !granted {
		t.Fatalf("grant: %v %v", granted, err)
	}
	r, err := store.Resolve(ctx, org, "ZW", now)
	if err != nil || r.Package == nil || r.Package.Code != m.Code || r.Package.ListingLimit != 1 || r.Package.Unlimited || r.Package.Default ||
		r.Package.PlanID == nil || *r.Package.PlanID != planID || r.Basis != BasisAssigned {
		t.Fatalf("the country's package mirrors the plan: %+v %v", r.Package, err)
	}
	// Granting again is a no-op (the subscription has its assignment).
	if err := inTx(func(tx pgx.Tx) (err error) { granted, err = GrantInvoiceTx(ctx, tx, grant); return }); err != nil || granted {
		t.Fatalf("second grant: %v %v", granted, err)
	}

	// One listing live: the limit of one is reached.
	expires := now.AddDate(0, 1, 0)
	listing(t, pool, fx.org, "PUBLISHED", &expires)
	var quota *QuotaError
	if err := enforce(org); !errors.As(err, &quota) || quota.Limit != 1 || quota.Used != 1 {
		t.Fatalf("at the limit: %v", err)
	}

	// The plan becomes unlimited: so does the package, and nothing is refused.
	m.Name, m.Limit = "Agency Unlimited", nil
	if err := inTx(func(tx pgx.Tx) error { return MirrorPlanTx(ctx, tx, m, now.Add(time.Minute)) }); err != nil {
		t.Fatal(err)
	}
	r, err = store.Resolve(ctx, org, "ZW", now)
	if err != nil || r.Package == nil || r.Package.Name != "Agency Unlimited" || !r.Package.Unlimited {
		t.Fatalf("after the plan changed: %+v %v", r.Package, err)
	}
	if err := enforce(org); err != nil {
		t.Fatalf("unlimited: %v", err)
	}
	u, err := store.Resolve(ctx, org, "ZW", now)
	if err != nil {
		t.Fatal(err)
	}
	if usage := usageOf(MarketView{Code: "ZW", Name: "Zimbabwe"}, u, []time.Time{expires}); usage.Limit != nil || usage.AtLimit {
		t.Fatalf("the usage of an unlimited package has no limit: %+v", usage)
	}
}
