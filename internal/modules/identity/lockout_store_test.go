package identity

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
)

// lockoutContract runs the wrong-password counting checks on a store.
func lockoutContract(t *testing.T, s LockoutStore) {
	t.Helper()
	ctx := context.Background()
	key := hashToken("lockout:" + uuid.NewString())
	now := time.Now().UTC().Truncate(time.Microsecond)
	const max, window, lockFor = 3, 10 * time.Minute, 5 * time.Minute

	fail := func(at time.Time) time.Time {
		t.Helper()
		until, err := s.RecordSignInFailure(ctx, key, at, window, max, lockFor)
		if err != nil {
			t.Fatal(err)
		}
		return until
	}
	locked := func(at time.Time) time.Time {
		t.Helper()
		until, err := s.SignInLockedUntil(ctx, key, at)
		if err != nil {
			t.Fatal(err)
		}
		return until
	}

	if !locked(now).IsZero() || !fail(now).IsZero() || !fail(now.Add(time.Second)).IsZero() {
		t.Fatal("under the limit must not lock")
	}
	until := fail(now.Add(2 * time.Second))
	if want := now.Add(2*time.Second + lockFor); !until.Equal(want) {
		t.Fatalf("locked until %s, want %s", until, want)
	}
	if got := locked(now.Add(time.Minute)); !got.Equal(until) {
		t.Fatalf("locked until %s, want %s", got, until)
	}
	// A correct password elsewhere does not lift a lock that is running.
	if err := s.ClearSignInFailures(ctx, key, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := locked(now.Add(2 * time.Minute)); !got.Equal(until) {
		t.Fatalf("a running lock must survive a correct password: %s", got)
	}
	if !locked(until.Add(time.Second)).IsZero() {
		t.Fatal("the lock must end by itself")
	}

	// After the lock the count starts again; an old count is forgotten.
	later := until.Add(time.Minute)
	if !fail(later).IsZero() || !fail(later.Add(time.Second)).IsZero() {
		t.Fatal("the count must start again after a lock")
	}
	if !fail(later.Add(window+time.Minute)).IsZero() || !fail(later.Add(window+2*time.Minute)).IsZero() {
		t.Fatal("failures older than the window must not count")
	}
	// A correct password clears the count.
	at := later.Add(window + 3*time.Minute)
	if err := s.ClearSignInFailures(ctx, key, at); err != nil {
		t.Fatal(err)
	}
	if !fail(at).IsZero() || !fail(at).IsZero() {
		t.Fatal("the count must be cleared by a correct password")
	}
	if fail(at).IsZero() {
		t.Fatal("the third failure must lock")
	}
}

func TestMemoryLockoutStore(t *testing.T) { lockoutContract(t, NewMemoryStore()) }

func TestPostgresLockoutStore(t *testing.T) {
	lockoutContract(t, NewPostgresStore(openTestDatabase(t)))
}
