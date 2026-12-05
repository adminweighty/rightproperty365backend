package listings

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"rightproperty365.com/backend/internal/platform/migrate"
	"rightproperty365.com/backend/migrations"
)

// TestPostgresRentalFilterRuns sends the SQL of every kind of rental to a
// real database: the results, the count and every facet. It checks that the
// statements are valid and agree with each other; which listing is which
// kind is checked against the sample data in internal/app (TestRentalKinds).
func TestPostgresRentalFilterRuns(t *testing.T) {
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
	store := NewPostgresStore(pool)

	totals := map[string]int{}
	for _, venues := range [][]uuid.UUID{nil, {}, {uuid.New(), uuid.New()}} {
		for _, rental := range []string{"", RentalLong, RentalShort, RentalVenue, RentalLet} {
			q := Query{Deal: DealRent, Rental: rental, HourlyTypes: []string{"office", "showroom"}, VenueIDs: venues, Page: 1, PageSize: 12}
			hits, err := store.Search(ctx, q, time.Now())
			if err != nil {
				t.Fatalf("rental=%q with %d venues: %v", rental, len(venues), err)
			}
			totals[rental] = hits.Total
		}
		// No listing is one of the made-up venues, so nothing is a venue and
		// long and short together are every rental.
		if totals[RentalVenue] != 0 || totals[RentalLet] != totals[""] || totals[RentalLong]+totals[RentalShort] != totals[RentalLet] {
			t.Fatalf("totals do not agree: %v", totals)
		}
	}
}
