package packages

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"rightproperty365.com/backend/internal/platform/adminaudit"
)

// A downgrade leaves the account over its limit: it gets a grace period and
// one notice; when the grace ends the listings over the limit are hidden
// (paused first, then the oldest); they come back when there is room.
func TestOverQuotaGrace(t *testing.T) {
	pool := openTestDatabase(t)
	ctx := context.Background()
	fx := seedRows(t, pool)
	s := NewPostgresStore(pool)
	t0 := time.Now().UTC().Truncate(time.Microsecond)
	acct := Account{Kind: KindOrganisation, ID: fx.org}
	index := ListingIndexEvent{Type: "LISTING_UPDATED", Aggregate: "listing"}
	grace := 14 * 24 * time.Hour
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM outbox_events WHERE aggregate_id = $1 OR aggregate_id IN (SELECT id FROM listings WHERE organisation_id = $1)`, fx.org)
		_, _ = pool.Exec(ctx, `DELETE FROM package_over_quota WHERE account_id = $1`, fx.org)
		_, _ = pool.Exec(ctx, `DELETE FROM listing_package_assignments WHERE organisation_id = $1`, fx.org)
		_, _ = pool.Exec(ctx, `DELETE FROM listing_packages WHERE code LIKE '%' || $1`, fx.suffix)
		_, _ = pool.Exec(ctx, `DELETE FROM listings WHERE organisation_id = $1`, fx.org)
	})
	assign := func(p Package) {
		t.Helper()
		if _, err := s.Assign(ctx, Assignment{ID: uuid.New(), Account: acct, MarketCode: "ZW", PackageID: p.ID, StartsOn: Day(t0),
			Source: SourceAdmin, AssignedByName: "Package Admin", CreatedAt: t0}, func([]Assignment) adminaudit.Event {
			return adminaudit.New(fx.admin, "Package Admin", adminaudit.ActionPackageAssigned, adminaudit.TargetOrganisation, fx.org.String(), "x", "", nil, nil, t0)
		}); err != nil {
			t.Fatal(err)
		}
	}
	big, small := testPackage(fx, "BIG", 5, false, t0), testPackage(fx, "SMALL", 2, false, t0)
	for _, p := range []Package{big, small} {
		if err := s.CreatePackage(ctx, p, audit(fx, adminaudit.ActionPackageCreated, p.ID.String(), t0)); err != nil {
			t.Fatal(err)
		}
	}
	assign(big)
	expires := t0.Add(90 * 24 * time.Hour)
	add := func(status string, publishedDaysAgo int) uuid.UUID {
		id := listing(t, pool, fx.org, status, &expires)
		if _, err := pool.Exec(ctx, `UPDATE listings SET published_at = $2 WHERE id = $1`, id, t0.AddDate(0, 0, -publishedDaysAgo)); err != nil {
			t.Fatal(err)
		}
		return id
	}
	oldest, middle, newest, paused := add("PUBLISHED", 30), add("PUBLISHED", 20), add("PUBLISHED", 10), add("PAUSED", 40)

	sweep := func(at time.Time, g time.Duration) OverQuotaResult {
		t.Helper()
		var out OverQuotaResult
		if err := s.inTx(ctx, func(tx pgx.Tx) error { return sweepAccount(ctx, tx, acct, "ZW", at, g, index, &out) }); err != nil {
			t.Fatal(err)
		}
		return out
	}
	hiddenOf := func(at time.Time) map[uuid.UUID]bool {
		t.Helper()
		rows, err := pool.Query(ctx, `SELECT l.id FROM listings l WHERE l.organisation_id = $1 AND `+quotaHidden, fx.org)
		if err != nil {
			t.Fatal(err)
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			t.Fatal(err)
		}
		out := map[uuid.UUID]bool{}
		for _, id := range ids {
			out[id] = true
		}
		return out
	}
	events := func(eventType string) []OverQuotaPayload {
		t.Helper()
		rows, err := pool.Query(ctx, `SELECT payload FROM outbox_events WHERE aggregate_id = $1 AND event_type = $2 ORDER BY created_at`, fx.org, eventType)
		if err != nil {
			t.Fatal(err)
		}
		raws, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
		if err != nil {
			t.Fatal(err)
		}
		var out []OverQuotaPayload
		for _, raw := range raws {
			var p OverQuotaPayload
			if err := json.Unmarshal(raw, &p); err != nil {
				t.Fatal(err)
			}
			out = append(out, p)
		}
		return out
	}

	// Within the limit: nothing happens.
	if r := sweep(t0, grace); r.Started+r.Enforced+r.Hidden != 0 {
		t.Fatalf("within the limit: %+v", r)
	}
	if _, found, err := s.OverQuotaState(ctx, acct, "ZW", t0); err != nil || found {
		t.Fatalf("no state expected: %v %v", found, err)
	}

	// A smaller package: the grace starts, with one notice.
	assign(small)
	if r := sweep(t0, grace); r.Started != 1 || r.Hidden != 0 {
		t.Fatalf("grace start: %+v", r)
	}
	st, found, err := s.OverQuotaState(ctx, acct, "ZW", t0)
	if err != nil || !found || !st.GraceEndsAt.Equal(t0.Add(grace)) || st.EnforcedAt != nil || st.Hidden != 0 {
		t.Fatalf("state: %+v %v %v", st, found, err)
	}
	started := events(EventOverQuotaStarted)
	if len(started) != 1 || started[0].OverBy != 2 || started[0].Limit != 2 || started[0].Live != 4 || !started[0].GraceEndsAt.Equal(t0.Add(grace)) || started[0].PackageName != "SMALL" {
		t.Fatalf("started events: %+v", started)
	}
	if r := sweep(t0.Add(24*time.Hour), grace); r.Started+r.Enforced != 0 || len(events(EventOverQuotaStarted)) != 1 {
		t.Fatalf("during the grace nothing more is sent: %+v", r)
	}
	if len(hiddenOf(t0)) != 0 {
		t.Fatal("nothing is hidden during the grace")
	}

	// Grace over: the paused one and the oldest published one are hidden.
	t1 := t0.Add(grace + time.Hour)
	if r := sweep(t1, grace); r.Enforced != 1 || r.Hidden != 2 {
		t.Fatalf("enforcement: %+v", r)
	}
	if h := hiddenOf(t1); len(h) != 2 || !h[paused] || !h[oldest] {
		t.Fatalf("hidden: %v (paused %s, oldest %s)", h, paused, oldest)
	}
	if e := events(EventOverQuotaEnforced); len(e) != 1 || e[0].OverBy != 2 {
		t.Fatalf("enforced events: %+v", e)
	}
	var indexed int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM outbox_events WHERE event_type = 'LISTING_UPDATED' AND aggregate_id = ANY($1)`,
		[]uuid.UUID{paused, oldest}).Scan(&indexed); err != nil || indexed != 2 {
		t.Fatalf("search index events: %d %v", indexed, err)
	}
	// Hidden listings are not counted, so the account is at its limit, not over.
	if live, err := s.LiveListings(ctx, acct, "ZW", t1); err != nil || len(live) != 2 {
		t.Fatalf("counted: %d %v", len(live), err)
	}
	if r := sweep(t1.Add(time.Hour), grace); r.Started+r.Enforced+r.Restored != 0 {
		t.Fatalf("a settled account is left alone: %+v", r)
	}

	// Room appears: the published one comes back first.
	if _, err := pool.Exec(ctx, `UPDATE listings SET status = 'ARCHIVED' WHERE id = $1`, newest); err != nil {
		t.Fatal(err)
	}
	t2 := t1.Add(2 * time.Hour)
	if r := sweep(t2, grace); r.Restored != 1 {
		t.Fatalf("restore: %+v", r)
	}
	if h := hiddenOf(t2); len(h) != 1 || !h[paused] {
		t.Fatalf("after the restore: %v", h)
	}
	// A hidden listing published again is public: the mark is for one publication.
	if _, err := pool.Exec(ctx, `UPDATE listings SET status = 'PUBLISHED', published_at = $2 WHERE id = $1`, paused, t2.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if h := hiddenOf(t2); len(h) != 0 {
		t.Fatalf("a new publication is not hidden: %v", h)
	}
	_ = middle

	// The larger package again: everything is cleared.
	assign(big)
	if r := sweep(t2.Add(time.Hour), grace); r.Cleared != 1 {
		t.Fatalf("clear: %+v", r)
	}
	if _, found, err := s.OverQuotaState(ctx, acct, "ZW", t2); err != nil || found {
		t.Fatalf("state after clearing: %v %v", found, err)
	}

	// Hiding switched off: an account over its limit is left alone.
	assign(small)
	add("PUBLISHED", 1)
	if r := sweep(t2.Add(2*time.Hour), -1); r.Started+r.Enforced+r.Hidden != 0 {
		t.Fatalf("hiding off: %+v", r)
	}
}
