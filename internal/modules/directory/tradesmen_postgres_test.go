package directory

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"rightproperty365.com/backend/internal/platform/migrate"
	"rightproperty365.com/backend/migrations"
)

func openTradesmanDatabase(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("RP365_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("RP365_TEST_DATABASE_URL is not set: the Postgres store is only exercised against a throwaway database")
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
	return pool
}

// TestPostgresTradesmen runs the SQL of the Tradesmen directory: a business
// made on opting in, the selection, the public list and its filters, and
// opting out.
func TestPostgresTradesmen(t *testing.T) {
	pool := openTradesmanDatabase(t)
	ctx := context.Background()
	store := NewPostgresStore(pool)
	now := time.Now().UTC().Truncate(time.Microsecond)
	user := uuid.New()
	tag := user.String()[:8]
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, email, full_name, status, email_verified_at, password_hash) VALUES ($1, $2, 'Trade Tester', 'ACTIVE', now(), 'x')`,
		user, "tradesmen."+tag+"@example.test"); err != nil {
		t.Fatal(err)
	}
	name := "Zzq Roofing " + tag
	mk := func() Record {
		t.Helper()
		rec, err := store.CreateBusiness(ctx, NewBusiness{
			ProfileID: uuid.New(), OrganisationID: uuid.New(), UserID: user, Name: name, Description: "Roofs and gutters.",
			Slug: "zzq-roofing-" + tag, MarketCode: "ZW", CityName: "Harare", At: now,
		})
		if err != nil {
			t.Fatal(err)
		}
		return rec
	}
	first, second := mk(), mk()
	if first.Kind != KindServiceProviders || first.Slug != "zzq-roofing-"+tag || second.Slug != first.Slug+"-2" {
		t.Fatalf("profiles: %q %q %q", first.Kind, first.Slug, second.Slug)
	}
	var owners int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM memberships m JOIN organisations o ON o.id = m.organisation_id
		WHERE m.user_id = $1 AND m.role = 'OWNER' AND o.kind = $2`, user, OrganisationKindServiceProvider).Scan(&owners); err != nil || owners != 2 {
		t.Fatalf("owner memberships = %d, %v", owners, err)
	}

	if listed, services, exists, err := store.TradesmanListing(ctx, first.ID); err != nil || listed || exists || len(services) != 0 {
		t.Fatalf("before: %v %v %v %v", listed, services, exists, err)
	}
	// The services are whatever the catalogue held when it was checked: the
	// store keeps codes and does not judge them.
	if err := store.SaveTradesmanListing(ctx, first.ID, true, []string{"zz-roofing", "zz-gutters"}, user, now); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveTradesmanListing(ctx, second.ID, true, []string{"zz-gutters"}, user, now); err != nil {
		t.Fatal(err)
	}
	ids := func(services []string, f Filter) []uuid.UUID {
		t.Helper()
		recs, total, err := store.TradesmanList(ctx, f, services, 48, 0)
		if err != nil || total != len(recs) {
			t.Fatalf("list: total %d of %d, %v", total, len(recs), err)
		}
		out := []uuid.UUID{}
		for _, r := range recs {
			out = append(out, r.ID)
		}
		return out
	}
	if got := ids([]string{"zz-roofing"}, Filter{}); !slices.Equal(got, []uuid.UUID{first.ID}) {
		t.Fatalf("by one service: %v", got)
	}
	if got := ids([]string{"zz-roofing", "zz-gutters"}, Filter{}); len(got) != 2 {
		t.Fatalf("each profile once: %v", got)
	}
	if got := ids(nil, Filter{}); len(got) != 0 {
		t.Fatalf("no services, nobody: %v", got)
	}
	if got := ids([]string{"zz-gutters"}, Filter{Q: "zzq " + tag}); len(got) != 2 {
		t.Fatalf("keyword in the name: %v", got)
	}
	if got := ids([]string{"zz-gutters"}, Filter{Q: "nothing-says-this"}); len(got) != 0 {
		t.Fatalf("keyword nobody has: %v", got)
	}
	// A keyword that names a service finds those who offer it.
	if got := ids([]string{"zz-roofing", "zz-gutters"}, Filter{Q: "nothing-says-this", QServices: []string{"zz-roofing"}}); !slices.Equal(got, []uuid.UUID{first.ID}) {
		t.Fatalf("keyword naming a service: %v", got)
	}
	sel, err := store.TradesmanSelections(ctx, []uuid.UUID{first.ID, second.ID})
	if err != nil || !slices.Equal(sel[first.ID], []string{"zz-gutters", "zz-roofing"}) || !slices.Equal(sel[second.ID], []string{"zz-gutters"}) {
		t.Fatalf("selections: %v %v", sel, err)
	}

	// Opting out keeps the selection and leaves the public list.
	if err := store.SaveTradesmanListing(ctx, first.ID, false, nil, user, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if listed, services, exists, err := store.TradesmanListing(ctx, first.ID); err != nil || listed || !exists || len(services) != 2 {
		t.Fatalf("after opting out: %v %v %v %v", listed, services, exists, err)
	}
	if got := ids([]string{"zz-roofing", "zz-gutters"}, Filter{}); !slices.Equal(got, []uuid.UUID{second.ID}) {
		t.Fatalf("after opting out: %v", got)
	}
	if sel, _ := store.TradesmanSelections(ctx, []uuid.UUID{first.ID}); len(sel) != 0 {
		t.Fatalf("selections of a withdrawn listing: %v", sel)
	}
	// A profile that is not public is not listed, whatever it chose.
	if _, err := pool.Exec(ctx, `UPDATE directory_profiles SET verified = false WHERE id = $1`, second.ID); err != nil {
		t.Fatal(err)
	}
	if got := ids([]string{"zz-gutters"}, Filter{}); len(got) != 0 {
		t.Fatalf("an unverified profile is listed: %v", got)
	}
}
