package identity

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

// analyticsChoiceStoreContract is run on the memory store and, behind
// RP365_TEST_DATABASE_URL, on Postgres (API 0.80.0).
func analyticsChoiceStoreContract(t *testing.T, store Store, suffix string) {
	t.Helper()
	ctx := context.Background()
	at := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	id := newMarketingUser(t, store, "ac-"+suffix+"@example.test", false, true, at)
	load := func() User {
		u, err := store.UserByID(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	if v := load().analyticsChoiceView(); v.Choice != nil || v.UpdatedAt != nil {
		t.Fatalf("a new account: %+v", v)
	}
	if err := store.SetAnalyticsChoice(ctx, id, AnalyticsRefused, at); err != nil {
		t.Fatal(err)
	}
	if u := load(); u.AnalyticsChoice != AnalyticsRefused || u.AnalyticsChoiceAt == nil || !u.AnalyticsChoiceAt.Equal(at) {
		t.Fatalf("refused: %q %v", u.AnalyticsChoice, u.AnalyticsChoiceAt)
	}
	// The same choice later keeps the first time.
	if err := store.SetAnalyticsChoice(ctx, id, AnalyticsRefused, at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if u := load(); !u.AnalyticsChoiceAt.Equal(at) {
		t.Fatalf("the same choice moved its time: %v", u.AnalyticsChoiceAt)
	}
	if err := store.SetAnalyticsChoice(ctx, id, AnalyticsAllowed, at.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if u := load(); u.AnalyticsChoice != AnalyticsAllowed || !u.AnalyticsChoiceAt.Equal(at.Add(2*time.Hour)) {
		t.Fatalf("allowed: %q %v", u.AnalyticsChoice, u.AnalyticsChoiceAt)
	}
	if err := store.SetAnalyticsChoice(ctx, uuid.New(), AnalyticsAllowed, at); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown user: %v", err)
	}
}

func TestMemoryAnalyticsChoiceStoreContract(t *testing.T) {
	analyticsChoiceStoreContract(t, NewMemoryStore(), uuid.NewString()[:8])
}

func TestPostgresAnalyticsChoiceStoreContract(t *testing.T) {
	pool := openTestDatabase(t)
	analyticsChoiceStoreContract(t, NewPostgresStore(pool), uuid.NewString()[:8])
	// The table refuses another word, and a choice without its time.
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `UPDATE users SET analytics_choice = 'MAYBE' WHERE email LIKE 'ac-%@example.test'`); err == nil {
		t.Fatal("an unknown choice was accepted")
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET analytics_choice_at = NULL WHERE email LIKE 'ac-%@example.test'`); err == nil {
		t.Fatal("a choice without its time was accepted")
	}
}
