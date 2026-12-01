package packages

// Pricing packages (API 0.63.0): a listing package that mirrors a
// subscription plan. Administrators edit the plan (its name, its listing
// limit, whether it is offered); the package that enforces the limit is
// written from it. A country's mirrored package is created the first time a
// subscription to the plan is paid there (GrantInvoiceTx), and every mirrored
// package of a plan is changed with the plan (MirrorPlanTx).
//
// With RequirePackage on, an organisation with no package in force cannot
// make a listing live (NoPackageError). A direct owner (a landlord or seller
// without an organisation) is not affected.

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// CodePackageRequired is answered by listing management when an organisation
// with no package tries to make a listing live.
const CodePackageRequired = "LISTING_PACKAGE_REQUIRED"

// Mirror is a subscription plan as a listing package: what a mirrored
// package is written from.
type Mirror struct {
	PlanID      uuid.UUID
	Code        string
	Name        string
	Description string
	// Limit nil is unlimited.
	Limit  *int
	Active bool
	Sort   int
}

// limit returns the listing limit and whether the mirror is unlimited.
func (m Mirror) limit() (int, bool) {
	if m.Limit == nil {
		return 0, true
	}
	return min(max(*m.Limit, 0), MaxListingLimit), false
}

// pkg is the mirrored package of a market.
func (m Mirror) pkg(market string, at time.Time) Package {
	limit, unlimited := m.limit()
	plan := m.PlanID
	return Package{ID: uuid.New(), MarketCode: market, Code: m.Code, Name: m.Name, Description: m.Description, ListingLimit: limit,
		Unlimited: unlimited, PlanID: &plan, Active: m.Active, Sort: m.Sort, Prices: []Price{}, CreatedAt: at.UTC(), UpdatedAt: at.UTC()}
}

// NoPackageError is a go-live refused because the organisation holds no
// package in the market (409 LISTING_PACKAGE_REQUIRED).
type NoPackageError struct {
	MarketCode string
	Account    Account
}

func (e *NoPackageError) Error() string {
	return fmt.Sprintf("no listing package in %s", e.MarketCode)
}

// NoPackageMessage is the message of 409 LISTING_PACKAGE_REQUIRED.
func NoPackageMessage(marketName string) string {
	return fmt.Sprintf("The advertiser has no pricing package in %s. This listing can be approved once they have subscribed to one.", marketName)
}

var requirePackage atomic.Bool

// SetRequirePackage turns the rule on or off: with it on, an organisation
// with no package in force cannot make a listing live.
func SetRequirePackage(on bool) { requirePackage.Store(on) }

// RequirePackage reports whether the rule is on.
func RequirePackage() bool { return requirePackage.Load() }

// refusesWithout reports whether acct may not go live without a package.
func refusesWithout(acct Account) bool {
	return requirePackage.Load() && acct.Kind == KindOrganisation
}

// CheckLimit is the quota rule of a go-live, shared by both stores: r is the
// package that applies, live the account's other active listings.
func CheckLimit(r Resolved, live int, acct Account, market string) error {
	switch {
	case r.Package == nil && refusesWithout(acct):
		return &NoPackageError{MarketCode: market, Account: acct}
	case r.Package == nil, r.Package.Unlimited:
		return nil
	case live >= r.Package.ListingLimit:
		return &QuotaError{Limit: r.Package.ListingLimit, Used: live, Package: *r.Package, MarketCode: market, Account: acct}
	}
	return nil
}

// MirrorPlanTx writes a plan's change to every package that mirrors it,
// inside the plan's transaction. A package that is no longer offered stops
// being a market's default.
func MirrorPlanTx(ctx context.Context, tx pgx.Tx, m Mirror, at time.Time) error {
	limit, unlimited := m.limit()
	if _, err := tx.Exec(ctx, `
		UPDATE listing_packages SET name = $2, description = $3, listing_limit = $4, unlimited = $5, active = $6,
			is_default = is_default AND $6, sort_order = $7, updated_at = $8
		WHERE plan_id = $1`, m.PlanID, m.Name, m.Description, limit, unlimited, m.Active, m.Sort, at); err != nil {
		return fmt.Errorf("mirror plan to its packages: %w", err)
	}
	return nil
}

// createMirror makes the market's package for a plan when none has its code
// there, and returns the market's active packages with that code.
func createMirror(ctx context.Context, tx pgx.Tx, market string, m Mirror, at time.Time) ([]Package, error) {
	p := m.pkg(market, at)
	if _, err := tx.Exec(ctx, `
		INSERT INTO listing_packages (id, market_code, code, name, description, listing_limit, unlimited, plan_id, active, is_default,
			sort_order, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, false, $10, $11, $11)
		ON CONFLICT ON CONSTRAINT listing_packages_code_per_market DO NOTHING`,
		p.ID, p.MarketCode, p.Code, p.Name, p.Description, p.ListingLimit, p.Unlimited, p.PlanID, p.Active, p.Sort, p.CreatedAt); err != nil {
		return nil, fmt.Errorf("create mirrored package: %w", err)
	}
	return readPackages(ctx, tx, `p.market_code = $1 AND p.code = $2 AND p.active`, market, m.Code)
}

// MirrorPlan is MirrorPlanTx of the memory store.
func (s *MemoryStore) MirrorPlan(m Mirror, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	limit, unlimited := m.limit()
	for id, p := range s.packages {
		if p.PlanID == nil || *p.PlanID != m.PlanID {
			continue
		}
		p.Name, p.Description, p.ListingLimit, p.Unlimited, p.Active, p.Sort, p.UpdatedAt = m.Name, m.Description, limit, unlimited, m.Active, m.Sort, at.UTC()
		p.Default = p.Default && m.Active
		s.packages[id] = p
	}
}
