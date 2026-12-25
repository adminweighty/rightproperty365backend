package devseed

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"rightproperty365.com/backend/internal/modules/directory"
	"rightproperty365.com/backend/internal/modules/identity"
	"rightproperty365.com/backend/internal/platform/auth"
	"rightproperty365.com/backend/internal/platform/migrate"
	"rightproperty365.com/backend/internal/platform/storage"
	"rightproperty365.com/backend/migrations"
)

// serviceCategories maps every seeded service to its category.
func serviceCategories() map[string]string {
	out := map[string]string{}
	for _, c := range ServiceCatalogue() {
		for _, s := range c.Services {
			out[s[0]] = c.Code
		}
	}
	return out
}

// listedProfiles are the sample listings, one per profile (an agency's owner
// and its manager share theirs).
func listedProfiles() []TradesmanSample {
	var out []TradesmanSample
	seen := map[uuid.UUID]bool{}
	for _, s := range TradesmanSamples() {
		if !seen[s.ProfileID] {
			seen[s.ProfileID] = true
			out = append(out, s)
		}
	}
	return out
}

// The sample Tradesmen directory: every eligible role has a listed account,
// every category has providers, some providers span categories, and the
// seekers and the opted-out accounts have nothing.
func TestTradesmanSamples(t *testing.T) {
	category := serviceCategories()
	accounts := map[string]Account{}
	for _, a := range Accounts() {
		accounts[a.Email] = a
	}
	profiles := map[string]Profile{}
	for _, p := range Profiles() {
		profiles[p.Key()] = p
	}
	businesses := map[string]TradesmanBusiness{}
	for _, b := range TradesmanBusinesses() {
		if _, taken := profiles[b.Key()]; taken {
			t.Fatalf("%s is already a sample profile", b.Key())
		}
		businesses[b.Key()] = b
	}

	roles, perCategory, multi := map[string]bool{}, map[string]int{}, 0
	seenProfile, seenEmail := map[uuid.UUID][]string{}, map[string]bool{}
	for _, s := range TradesmanSamples() {
		a, ok := accounts[s.Email]
		if !ok || s.Role == "" || s.ProfileID == uuid.Nil {
			t.Fatalf("%s: account %q, role %q, profile %s", s.Profile, s.Email, s.Role, s.ProfileID)
		}
		// Two accounts may manage one listing; it is still one listing.
		first, shared := seenProfile[s.ProfileID]
		if seenEmail[s.Email] || (shared && !slices.Equal(first, s.Services)) {
			t.Fatalf("%s (%s) is listed twice", s.Profile, s.Email)
		}
		seenProfile[s.ProfileID], seenEmail[s.Email] = s.Services, true
		if s.Role == identity.AccountRoleConsumer || s.Role == identity.AccountRoleTenant {
			t.Fatalf("%s is a seeker and must not be listed", s.Email)
		}
		if slices.Contains(TradesmenOptedOut, s.Email) {
			t.Fatalf("%s is meant to stay opted out", s.Email)
		}
		roles[s.Role] = true

		// The profile is the one the opt-in uses for that account: a
		// business they own or manage, else their own agent profile.
		if b, ok := businesses[s.Profile]; ok {
			if b.Owner != a.ID {
				t.Fatalf("%s belongs to somebody else than %s", s.Profile, s.Email)
			}
		} else {
			p, ok := profiles[s.Profile]
			if !ok {
				t.Fatalf("%s is not a sample profile", s.Profile)
			}
			manages := a.Organisation != nil && a.Organisation.ID == p.Organisation.ID &&
				(a.MembershipRole == auth.RoleOwner || a.MembershipRole == auth.RoleManager)
			if p.Kind == directory.KindAgents {
				if manages || p.AgentUserID == nil || *p.AgentUserID != a.ID {
					t.Fatalf("%s: %s would not be listed with it", s.Profile, s.Email)
				}
			} else if !manages {
				t.Fatalf("%s: %s does not manage it", s.Profile, s.Email)
			}
		}

		if len(s.Services) == 0 || len(s.Services) > directory.MaxTradesmanServices {
			t.Fatalf("%s: %d services", s.Profile, len(s.Services))
		}
		cats := map[string]bool{}
		for i, code := range s.Services {
			if category[code] == "" || slices.Contains(s.Services[:i], code) {
				t.Fatalf("%s: service %q is unknown or repeated", s.Profile, code)
			}
			cats[category[code]] = true
		}
		if shared {
			continue
		}
		for c := range cats {
			perCategory[c]++
		}
		if len(cats) > 1 {
			multi++
		}
	}

	for _, role := range identity.SelectableAccountRoles() {
		seeker := role == identity.AccountRoleConsumer || role == identity.AccountRoleTenant
		if !seeker && !roles[role] {
			t.Errorf("no sample account with the role %s is listed", role)
		}
	}
	for _, c := range ServiceCatalogue() {
		if len(c.Services) > 0 && perCategory[c.Code] < 2 {
			t.Errorf("category %s has %d sample providers", c.Code, perCategory[c.Code])
		}
	}
	if multi < 5 {
		t.Errorf("only %d providers span more than one category", multi)
	}
	for _, email := range TradesmenOptedOut {
		a, ok := accounts[email]
		if !ok || len(a.AccountRoles) == 0 || a.AccountRoles[0] == identity.AccountRoleConsumer || a.AccountRoles[0] == identity.AccountRoleTenant {
			t.Errorf("%s must be an eligible sample account", email)
		}
	}
	for _, key := range tradesmanResetProfiles {
		if _, ok := profiles[key]; !ok {
			t.Errorf("%s is not a sample profile", key)
		}
	}
}

// The in-memory seed lists the same providers, and the service businesses'
// owners hold their membership.
func TestSeedMemoryTradesmen(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 8, 0, 0, 0, time.UTC)
	ds := directory.NewMemoryStore()
	for i := 0; i < 2; i++ { // twice: nothing doubles
		for _, r := range ProfileRecords(now) {
			ds.Put(r)
		}
		seedMemoryTradesmen(ds, now)
	}
	all, err := ds.TradesmanSelections(ctx, nil)
	if err != nil || len(all) != len(listedProfiles()) {
		t.Fatalf("%d listed of %d, %v", len(all), len(listedProfiles()), err)
	}
	for _, s := range TradesmanSamples() {
		got := slices.Clone(all[s.ProfileID])
		want := slices.Clone(s.Services)
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Fatalf("%s: %v, want %v", s.Profile, got, want)
		}
	}

	store := identity.NewMemoryStore()
	if err := SeedMemoryUsers(ctx, store, identity.Hasher{MemoryKiB: 64, Time: 1, Threads: 1}, "a-test-seed-password", now); err != nil {
		t.Fatal(err)
	}
	for _, b := range TradesmanBusinesses() {
		u, err := store.UserByID(ctx, b.Owner)
		if err != nil {
			t.Fatal(err)
		}
		owns := false
		for _, m := range u.Memberships {
			if m.OrganisationID == b.OrganisationID && m.Role == auth.RoleOwner {
				owns = true
			}
		}
		if !owns {
			t.Fatalf("%s does not own %s", u.Email, b.Name)
		}
	}
}

// The Postgres seed fills every category, can be run again without
// doubling anything, and puts a changed sample listing back.
func TestSeedPostgresTradesmenIsRerunnable(t *testing.T) {
	url := os.Getenv("RP365_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("RP365_TEST_DATABASE_URL is not set: the Postgres seed is only exercised against a throwaway database")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	migs, err := migrate.Load(migrations.FS)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrate.NewRunner(conn, migs).Up(ctx); err != nil {
		t.Fatal(err)
	}
	_ = conn.Close(ctx)
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	files, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	hasher := identity.Hasher{MemoryKiB: 64, Time: 1, Threads: 1}
	seed := func() {
		t.Helper()
		if err := SeedPostgres(ctx, pool, files, hasher, "Development-Seed-2026!", time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	samples := listedProfiles()
	ids := make([]uuid.UUID, 0, len(samples))
	services := 0
	for _, s := range samples {
		ids = append(ids, s.ProfileID)
		services += len(s.Services)
	}
	check := func(when string) {
		t.Helper()
		var listed, chosen, owners int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM tradesman_listings WHERE profile_id = ANY($1) AND status = 'LISTED'`, ids).Scan(&listed); err != nil {
			t.Fatal(err)
		}
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM tradesman_listing_services WHERE profile_id = ANY($1)`, ids).Scan(&chosen); err != nil {
			t.Fatal(err)
		}
		if listed != len(samples) || chosen != services {
			t.Fatalf("%s: %d listed of %d, %d services of %d", when, listed, len(samples), chosen, services)
		}
		for _, b := range TradesmanBusinesses() {
			if err := pool.QueryRow(ctx, `SELECT count(*) FROM memberships WHERE organisation_id = $1 AND user_id = $2 AND role = 'OWNER' AND status = 'ACTIVE'`,
				b.OrganisationID, b.Owner).Scan(&owners); err != nil || owners != 1 {
				t.Fatalf("%s: %d owners of %s, %v", when, owners, b.Slug, err)
			}
		}
		// Nobody but the samples was listed by the seed: not the seekers,
		// not the accounts left opted out.
		var others int
		if err := pool.QueryRow(ctx, `
			SELECT count(*) FROM tradesman_listings t JOIN directory_profiles p ON p.id = t.profile_id
			LEFT JOIN memberships m ON m.organisation_id = p.organisation_id AND m.role IN ('OWNER', 'MANAGER')
			JOIN users u ON u.id = COALESCE(p.agent_user_id, m.user_id)
			WHERE u.email = ANY($1) AND t.profile_id <> ALL($2)`,
			append([]string{identity.SeedConsumerEmail, TenantEmail}, TradesmenOptedOut...), ids).Scan(&others); err != nil || others != 0 {
			t.Fatalf("%s: %d listings of accounts that must have none, %v", when, others, err)
		}
		// Every category shows its sample providers on the public list.
		store := directory.NewPostgresStore(pool)
		for _, c := range ServiceCatalogue() {
			if len(c.Services) == 0 {
				continue
			}
			var codes []string
			want := 0
			for _, s := range c.Services {
				codes = append(codes, s[0])
			}
			for _, s := range samples {
				if slices.ContainsFunc(s.Services, func(code string) bool { return slices.Contains(codes, code) }) {
					want++
				}
			}
			recs, _, err := store.TradesmanList(ctx, directory.Filter{}, codes, 48, 0)
			if err != nil {
				t.Fatal(err)
			}
			got := 0
			for _, r := range recs {
				if slices.Contains(ids, r.ID) {
					got++
				}
			}
			if got != want || want < 2 {
				t.Fatalf("%s: category %s shows %d sample providers, want %d", when, c.Code, got, want)
			}
		}
	}
	seed()
	check("first run")
	seed()
	check("second run")

	// Somebody opts a sample out, changes another's services and opts the
	// first opted-out agent in: the next seed undoes all three.
	var chipo uuid.UUID
	for _, p := range Profiles() {
		if p.Key() == tradesmanResetProfiles[0] {
			chipo = p.ID
		}
	}
	store := directory.NewPostgresStore(pool)
	now := time.Now().UTC()
	if err := store.SaveTradesmanListing(ctx, ids[0], false, nil, uuid.Nil, now); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveTradesmanListing(ctx, ids[1], true, []string{"tiling"}, uuid.Nil, now); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveTradesmanListing(ctx, chipo, true, []string{"tiling"}, uuid.Nil, now); err != nil {
		t.Fatal(err)
	}
	seed()
	check("after changes")
	if _, _, exists, err := store.TradesmanListing(ctx, chipo); err != nil || exists {
		t.Fatalf("the opted-out agent still has a listing: %v", err)
	}
}
